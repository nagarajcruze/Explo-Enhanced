package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"explo/src/config"
	"explo/src/upgrade"
)

func TestNewUpgrader(t *testing.T) {
	cfg := func(system, mode, slskdURL string) *config.Config {
		c := &config.Config{System: system}
		c.Flags.Upgrade, c.DownloadCfg.Slskd.URL = mode, slskdURL
		return c
	}
	if _, err := newUpgrader(cfg("jellyfin", "stats", ""), "/data"); err == nil || !strings.Contains(err.Error(), "subsonic") {
		t.Errorf("Jellyfin: %v", err)
	}
	if _, err := newUpgrader(cfg("subsonic", "run", ""), "/data"); err == nil || !strings.Contains(err.Error(), "SLSKD_URL") {
		t.Errorf("upgrades without Soulseek: %v", err)
	}
	up, err := newUpgrader(cfg("subsonic", "stats", ""), "/data/") // stats need no Soulseek
	if err != nil {
		t.Fatal(err)
	}
	if up.Cfg.Root != "/data" || up.Cfg.Dir != filepath.Join("/data", "Upgraded") {
		t.Errorf("root %q, dir %q", up.Cfg.Root, up.Cfg.Dir)
	}
	c := cfg("subsonic", "file", "http://slskd:5030")
	c.UpgradeCfg.Dir = "/music/"
	if up, err := newUpgrader(c, "/music/explo"); err != nil || up.Cfg.Dir != "/music" {
		t.Errorf("UPGRADE_DIR: %v %q", err, up.Cfg.Dir)
	}
}

// --upgrade-stats against a Navidrome with an empty library: the dashboard file is written.
func TestRunUpgradeStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok"}}`))
	}))
	defer srv.Close()
	c := &config.Config{System: "subsonic"}
	c.Flags.Upgrade, c.ClientCfg.URL, c.ClientCfg.HTTPTimeout, c.ServerCfg.WebDataDir = "stats", srv.URL, 5, t.TempDir()
	if err := runUpgrade(c, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.ServerCfg.WebDataDir, "upgrades.json")); err != nil {
		t.Fatal("upgrades.json not written")
	}
}

// One notification per run: the songs it upgraded, and the ones it couldn't with the reason.
func TestNotifyResult(t *testing.T) {
	since := time.Now()
	before, during := since.Add(-time.Hour), since.Add(time.Minute)
	hukum := upgrade.Upgrade{Title: "Hukum", Album: "Jailer", At: before}
	vaathi := upgrade.Upgrade{Title: "Vaathi Coming", Album: "Master", At: during}
	kaavaalaa := upgrade.Upgrade{Title: "Kaavaalaa", Album: "Jailer", At: during}
	songs := []upgrade.Song{{Path: "a.opus", Title: "Naa Ready", Album: "Leo"}, {Path: "b.opus", Title: "Matta", Album: "GOAT"}, {Path: "c.opus", Title: "Monica", Album: "Coolie"}}
	failed := map[string]upgrade.Failure{"a.opus": {At: during, Reason: "no lossless copy"}, "b.opus": {At: during, Reason: "not real CD quality"},
		"c.opus": {At: before, Reason: "an earlier run"}}

	for name, c := range map[string]struct {
		st   *upgrade.State
		want string // "" = no notification
	}{
		"the run failed before it read anything": {nil, ""},
		"nothing in this run": {&upgrade.State{History: []upgrade.Upgrade{hukum}, Songs: songs, Failures: map[string]upgrade.Failure{"c.opus": failed["c.opus"]}}, ""},
		"all upgraded":        {&upgrade.State{History: []upgrade.Upgrade{hukum, vaathi, kaavaalaa}}, "Upgraded: Vaathi Coming (Master), Kaavaalaa (Jailer)"},
		"some failed": {&upgrade.State{History: []upgrade.Upgrade{hukum, vaathi}, Songs: songs, Failures: failed},
			"Upgraded: Vaathi Coming (Master). Not upgraded: Naa Ready (Leo): no lossless copy; Matta (GOAT): not real CD quality"},
		"all failed": {&upgrade.State{History: []upgrade.Upgrade{hukum}, Songs: songs, Failures: failed},
			"Not upgraded: Naa Ready (Leo): no lossless copy; Matta (GOAT): not real CD quality"},
	} {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		notifyResult(c.st, since)
		slog.SetDefault(prev)
		out := buf.String()
		if c.want == "" {
			if out != "" {
				t.Errorf("%s: no notification wanted, got %s", name, out)
			}
			continue
		}
		if !strings.Contains(out, `msg="`+c.want+`"`) || !strings.Contains(out, "notify=true") || strings.Count(out, "\n") != 1 {
			t.Errorf("%s:\n got %swant %s", name, out, c.want)
		}
	}
}

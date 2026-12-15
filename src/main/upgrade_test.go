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

// One notification per run, with the songs upgraded in it; none when nothing was.
func TestNotifyUpgraded(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	since := time.Now()
	earlier := upgrade.Upgrade{Title: "Hukum", Album: "Jailer", At: since.Add(-time.Hour)}

	notifyUpgraded(nil, since) // the run failed before it read anything
	notifyUpgraded(&upgrade.State{History: []upgrade.Upgrade{earlier}}, since)
	if buf.Len() != 0 {
		t.Fatalf("nothing upgraded in this run: no notification, got %s", buf.String())
	}
	notifyUpgraded(&upgrade.State{History: []upgrade.Upgrade{earlier,
		{Title: "Vaathi Coming", Album: "Master", At: since.Add(time.Minute)},
		{Title: "Kaavaalaa", Album: "Jailer", At: since.Add(2 * time.Minute)}}}, since)
	if out := buf.String(); !strings.Contains(out, `msg="Upgraded: Vaathi Coming (Master), Kaavaalaa (Jailer)"`) ||
		!strings.Contains(out, "notify=true") || strings.Count(out, "\n") != 1 {
		t.Fatalf("got %s", out)
	}
}

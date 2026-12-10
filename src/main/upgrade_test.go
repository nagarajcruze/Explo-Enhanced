package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"explo/src/config"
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

package main

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"explo/src/client"
	"explo/src/config"
	"explo/src/downloader"
	"explo/src/upgrade"
	"explo/src/util"
)

// runUpgrade handles --upgrade-stats, --upgrade and --upgrade-file. root is DOWNLOAD_DIR before
// a playlist folder is added to it: every Explo download lives under it.
func runUpgrade(cfg *config.Config, root string) error {
	up, err := newUpgrader(cfg, root)
	if err != nil {
		return err
	}
	started := time.Now()
	var st *upgrade.State
	switch cfg.Flags.Upgrade {
	case "stats":
		st, err = up.Stats()
	case "run":
		st, err = up.Upgrade("")
	default:
		st, err = up.Upgrade(cfg.Flags.UpgradeFile)
	}
	logSummary(st)
	notifyUpgraded(st, started)
	return err
}

// notifyUpgraded tells the notification services (Discord, …) which songs this run upgraded.
func notifyUpgraded(st *upgrade.State, since time.Time) {
	if st == nil {
		return
	}
	var songs []string
	for _, h := range st.History {
		if h.At.After(since) {
			songs = append(songs, fmt.Sprintf("%s (%s)", h.Title, h.Album))
		}
	}
	if len(songs) > 0 {
		slog.Info("Upgraded: "+strings.Join(songs, ", "), "notify", true)
	}
}

func newUpgrader(cfg *config.Config, root string) (*upgrade.Upgrader, error) {
	if cfg.System != "subsonic" {
		return nil, fmt.Errorf("upgrades need Navidrome or another Subsonic server (EXPLO_SYSTEM=subsonic), not %q", cfg.System)
	}
	if cfg.Flags.Upgrade != "stats" && cfg.DownloadCfg.Slskd.URL == "" {
		return nil, fmt.Errorf("upgrades download FLAC from Soulseek: set SLSKD_URL, SLSKD_API_KEY and SLSKD_DIR")
	}
	lib := client.NewSubsonic(cfg.ClientCfg, util.NewHttp(util.HttpClientConfig{Timeout: cfg.ClientCfg.HTTPTimeout}))
	if err := lib.GetAuth(); err != nil {
		return nil, err
	}
	slskd := downloader.NewSlskd(cfg.DownloadCfg.Slskd, root)
	slskd.AddHeader()
	u := cfg.UpgradeCfg
	if u.Dir == "" {
		u.Dir = filepath.Join(root, "Upgraded")
	}
	return &upgrade.Upgrader{
		Cfg: upgrade.Config{Root: filepath.Clean(root), Dir: filepath.Clean(u.Dir), DataDir: cfg.ServerCfg.WebDataDir,
			MinPlays: u.MinPlays, Starred: u.Starred, MaxPerRun: u.MaxPerRun, TrashDays: u.TrashDays, Fpcalc: u.Fpcalc},
		Lib: lib, Slskd: slskd, MB: slskd.MB, ScanTimeout: 30 * time.Minute,
	}, nil
}

func logSummary(st *upgrade.State) {
	if st == nil {
		return
	}
	count := map[string]int{}
	for _, s := range st.Songs {
		count[s.Status]++
	}
	slog.Info("upgrade: Explo downloads", "songs", len(st.Songs), "eligible", count[upgrade.StatusEligible],
		"waiting", count[upgrade.StatusWaiting], "failed", count[upgrade.StatusFailed], "upgraded_so_far", len(st.History))
}

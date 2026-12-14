package backend

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"explo/src/config"
	"explo/src/web"
	"explo/src/web/backend/app"
	"explo/src/web/backend/defs"
	"explo/src/web/backend/run"
	"explo/src/web/backend/playlist"
	"explo/src/web/backend/jobs"
	"explo/src/web/backend/settings"
	"explo/src/web/backend/auth"
)

// ConfigResponse is returned by GET /api/config.
type ConfigResponse struct {
	Values  map[string]string `json:"values"`
	Sources map[string]string `json:"sources"` // "env" | "file"
}

type Server struct {
	cfg            config.ServerConfig
	mux            *http.ServeMux
	server         *http.Server
	authStore      *auth.AuthStore
	settings       *settings.Settings
	cronJobs       *jobs.Jobs
	manualRun      *run.ManualRun
	customPlaylist *playlist.Playlist
}

func NewServer(cfg config.ServerConfig) *Server {
	sessionManager := auth.NewSessionManager(
		auth.NewInMemorySessionStore(),
		1*time.Hour,
		7*(24*time.Hour),
		"session",
	)

	authStore := auth.NewAuthStore(
		cfg.Username,
		cfg.Password,
		sessionManager,
	)
	webCfg := app.Config{
		WebEnvPath: cfg.WebEnvPath,
		WebDataDir: cfg.WebDataDir,
		ExploPath: cfg.ExploPath,
	}

	settings := settings.NewSettings(webCfg)

	cronJobs := jobs.NewJobs()
	manualRun := run.NewManualRun(webCfg)
	playlist := playlist.NewPlaylist(webCfg, settings)

	mux := http.NewServeMux()
	s := &Server{
		cfg: cfg,
		mux: mux,
		server: &http.Server{
			Addr:    cfg.Port,
			Handler: sessionManager.Handle(mux),
		},
		authStore:      authStore,
		settings:       settings,
		cronJobs:       cronJobs,
		manualRun:      manualRun,
		customPlaylist: playlist,
	}

	s.registerRoutes()
	return s
}

func (s *Server) Start() error {
	s.manualRun.InitServerLog()
	s.startJobs()
	coversDir := filepath.Join(s.cfg.WebDataDir, "cache", "covers")
	if _, err := os.Stat(coversDir); os.IsNotExist(err) {
		s.customPlaylist.PrefetchCovers()
	}
	if s.authStore.Disabled {
		slog.Warn("web UI authentication is DISABLED - UI_USERNAME and UI_PASSWORD are not set; anyone who can reach this address has full control over Explo")
	}
	slog.Info("Explo web UI started", "addr", s.server.Addr)
	go checkForUpdate()
	return s.server.ListenAndServe()
}

func checkForUpdate() {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://api.github.com/repos/LumePart/Explo/releases/latest")
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return
	}
	l := parseVer(release.TagName)
	c := parseVer(config.Version)
	newer := false
	for i := range 3 {
		if l[i] > c[i] {
			newer = true
			break
		}
		if l[i] < c[i] {
			break
		}
	}
	if newer {
		slog.Info("new version available!", "latest", release.TagName, "current", config.Version)
	}
}

func parseVer(v string) [3]int {
	v = strings.TrimPrefix(v, "v")
	parts := strings.SplitN(v, ".", 3)
	var out [3]int
	for i, p := range parts {
		if i >= 3 {
			break
		}
		_, _ = fmt.Sscanf(p, "%d", &out[i])
	}
	return out
}

// Jobs to register on startup
func (s *Server) startJobs() {

	coversDir := filepath.Join(s.cfg.WebDataDir, "cache", "covers")
	if err := s.cronJobs.RegisterCoverCleanup(
		"0 3 * * *", coversDir, s.cfg.CacheSizeMB<<20); err != nil {
		slog.Warn("failed to register cover cleanup job", "err", err.Error())
	}

	s.cronJobs.Watch(5*time.Second, []string{s.cfg.WebEnvPath, playlist.CustomPlaylistsPath(s.cfg.WebDataDir)}, s.scheduledJobs)
	s.cronJobs.Start()
}

// runDelay: a scheduled download starts this long after its minute, so a refresh due at the
// same minute has already marked its playlist busy.
const runDelay = 30 * time.Second

// scheduledJobs: an explo run for every *_SCHEDULE in .env (or the container env), and the
// custom playlists' refreshes. A playlist's download waits for its refresh, at most 30 min.
func (s *Server) scheduledJobs() []jobs.Job {
	data, _ := os.ReadFile(s.cfg.WebEnvPath)
	env := s.settings.ParseEnvText(string(data))
	var out []jobs.Job
	for name, r := range jobs.Runs(env, os.Environ()) {
		out = append(out, jobs.Job{Name: name, Cron: r.Schedule, Task: func() {
			time.Sleep(runDelay)
			if id := playlistID(r.Flags); id != "" && !s.customPlaylist.WaitRefresh(id, 30*time.Minute) {
				slog.Warn("schedule: refresh still running after 30 min, downloading with the current list", "job", name)
			}
			s.manualRun.RunScheduled(name, r.Flags)
		}})
	}
	return append(out, s.customPlaylist.RefreshJobs(env)...)
}

// playlistID is the custom playlist a run's flags name ("--playlist custom-…"), or "".
func playlistID(flags string) string {
	f := strings.Fields(strings.ReplaceAll(flags, "=", " "))
	for i := 0; i+1 < len(f); i++ {
		if (f[i] == "--playlist" || f[i] == "-p") && defs.CustomIDRe.MatchString(f[i+1]) {
			return f[i+1]
		}
	}
	return ""
}

// spaFS returns the filesystem to serve the frontend from.
// When WEB_DEV=true, serves directly from src/web/dist on disk so that
// running "npm run build" reflects changes without recompiling the binary.
func spaFS() (fs.FS, []byte) {
	if os.Getenv("WEB_DEV") == "true" {
		diskFS := os.DirFS("src/web/dist")
		index, _ := fs.ReadFile(diskFS, "index.html")
		return diskFS, index
	}
	embedded, _ := fs.Sub(web.DistFiles, "dist")
	index, _ := fs.ReadFile(embedded, "index.html")
	return embedded, index
}
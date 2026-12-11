package backend

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"sort"
	"sync"

	"explo/src/upgrade"
)

// The web UI is the only writer of the never list; this keeps two clicks from racing.
var neverMu sync.Mutex

func (s *Server) registerUpgradeRoutes() {
	s.mux.Handle("GET /api/ui/upgrades", s.auth(s.handleGetUpgrades))
	s.mux.Handle("POST /api/ui/upgrades/never", s.auth(s.handleSetNever))
	s.mux.Handle("POST /api/ui/upgrades/run", s.auth(s.manualRun.HandleUpgradeRun))
	s.mux.Handle("GET /api/ui/quality", s.auth(s.handleGetQuality))
}

// handleGetQuality returns the last quality check: the count of each verdict, and every FLAC
// that isn't real CD quality (the real ones can be thousands).
func (s *Server) handleGetQuality(w http.ResponseWriter, r *http.Request) {
	rep, err := upgrade.LoadQuality(s.cfg.WebDataDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	counts := map[string]int{}
	problems := []upgrade.Quality{}
	for _, q := range rep.Files {
		counts[q.Verdict]++
		if q.Verdict != upgrade.QualityReal {
			problems = append(problems, q)
		}
	}
	sort.Slice(problems, func(i, j int) bool { return problems[i].Path < problems[j].Path })
	writeJSON(w, map[string]any{"updated": rep.Updated, "folder": rep.Folder, "counts": counts, "problems": problems})
}

// handleGetUpgrades returns what the last explo upgrade run saved, plus the never list.
func (s *Server) handleGetUpgrades(w http.ResponseWriter, r *http.Request) {
	st, err := upgrade.LoadState(s.cfg.WebDataDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	never, err := upgrade.LoadNever(s.cfg.WebDataDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	paths := []string{}
	for p := range never {
		paths = append(paths, p)
	}
	writeJSON(w, map[string]any{"state": st, "never": paths})
}

// handleSetNever adds or removes one song from the never-upgrade list.
func (s *Server) handleSetNever(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path  string `json:"path"`
		Never bool   `json:"never"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !filepath.IsLocal(req.Path) {
		http.Error(w, "need a song path inside the download folder", http.StatusBadRequest)
		return
	}
	neverMu.Lock()
	defer neverMu.Unlock()
	never, err := upgrade.LoadNever(s.cfg.WebDataDir)
	if err == nil {
		never[filepath.Clean(req.Path)] = req.Never
		err = upgrade.SaveNever(s.cfg.WebDataDir, never)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("failed to encode response", "msg", err.Error())
	}
}

package playlist

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"explo/src/util"
	"explo/src/web/backend/defs"
	"explo/src/web/backend/jobs"
)

// RefreshJobs: one job per switched-on custom playlist (it has _FLAGS) with a refresh schedule,
// fetching its track list again.
func (p *Playlist) RefreshJobs(env map[string]string) []jobs.Job {
	var out []jobs.Job
	for _, plist := range loadCustomPlaylists(p.cfg.WebDataDir) {
		if plist.RefreshSchedule == "" || env[util.CustomEnvPrefix(plist.Name)+"_FLAGS"] == "" {
			continue
		}
		id := plist.ID
		out = append(out, jobs.Job{Name: "refresh " + plist.Name, Cron: plist.RefreshSchedule, Task: func() {
			if _, err := p.refresh(id, env); err != nil {
				slog.Warn("custom-playlists: refresh failed", "id", id, "err", err)
			}
		}})
	}
	return out
}

// WaitRefresh waits while the playlist's refresh is queued or running; false after max.
func (p *Playlist) WaitRefresh(id string, max time.Duration) bool {
	return p.refreshing.Wait(id, max)
}

// refresh fetches the playlist's track list again, saves it for the next download and returns its
// size. Refreshes go one at a time; the playlist is marked busy from the start, queued or not, so
// its download waits for the new list.
func (p *Playlist) refresh(id string, env map[string]string) (int, error) {
	defer p.refreshing.Hold(id)()
	p.refreshes.Lock()
	defer p.refreshes.Unlock()

	plist := GetCustomPlaylist(p.cfg.WebDataDir, id)
	if plist == nil {
		return 0, errors.New("playlist deleted")
	}
	slog.Info("custom-playlists: refreshing", "id", plist.ID, "name", plist.Name, "source", plist.Source)
	result, err := fetchCustomPlaylistTracks(*plist, env)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch playlist: %w", err)
	}
	if !writePreliminaryCache(p.cfg.WebDataDir, id, result.Tracks) {
		return 0, errors.New("failed to write playlist cache")
	}
	downloadAndCacheCovers(p.cfg.WebDataDir, id, result.Tracks)

	// Read again: the list may have been edited during the fetch, which can take minutes.
	playlists := loadCustomPlaylists(p.cfg.WebDataDir)
	for i := range playlists {
		if playlists[i].ID == id {
			playlists[i].LastFetched = time.Now().UTC()
		}
	}
	if err := saveCustomPlaylists(p.cfg.WebDataDir, playlists); err != nil {
		slog.Error("custom-playlists: failed to save after refresh", "err", err)
	}
	return len(result.Tracks), nil
}

// HandleSaveRefreshSchedule sets a custom playlist's refresh schedule from the editor's fields
// (day -2 = never, -1 = every day, 0–6 = weekday, 100 = monthly; hour; minute).
func (p *Playlist) HandleSaveRefreshSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !defs.CustomIDRe.MatchString(id) {
		http.Error(w, "invalid playlist id", http.StatusBadRequest)
		return
	}
	var body struct {
		Day    int `json:"day"`
		Hour   int `json:"hour"`
		Minute int `json:"minute"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	cron, err := defs.Cron(body.Day, body.Hour, body.Minute)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	playlists := loadCustomPlaylists(p.cfg.WebDataDir)
	for i := range playlists {
		if playlists[i].ID == id {
			playlists[i].RefreshSchedule, playlists[i].RefreshDays = cron, 0
			if err := saveCustomPlaylists(p.cfg.WebDataDir, playlists); err != nil {
				http.Error(w, "failed to save: "+err.Error(), http.StatusInternalServerError)
				return
			}
			slog.Info("custom-playlists: refresh schedule saved", "id", id, "cron", cron)
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	http.Error(w, "playlist not found", http.StatusNotFound)
}

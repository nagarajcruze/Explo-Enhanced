package playlist

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"explo/src/web/backend/app"
)

func writePlaylists(t *testing.T, dir string, pl []CustomPlaylist) {
	t.Helper()
	data, _ := json.Marshal(pl)
	if err := os.WriteFile(customPlaylistsPath(dir), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// Playlists imported before the refresh schedule existed keep refreshing as they were set to.
func TestOldRefreshDaysBecomeASchedule(t *testing.T) {
	dir := t.TempDir()
	monday := time.Date(2026, 12, 7, 15, 27, 0, 0, time.UTC)
	writePlaylists(t, dir, []CustomPlaylist{
		{ID: "custom-week", RefreshDays: 7, LastFetched: monday},
		{ID: "custom-2weeks", RefreshDays: 14, LastFetched: monday}, // cron has no "every 2 weeks"
		{ID: "custom-day", RefreshDays: 1, LastFetched: monday},
		{ID: "custom-month", RefreshDays: 30, LastFetched: monday},
		{ID: "custom-never", RefreshDays: 0, LastFetched: monday},
		{ID: "custom-new", RefreshSchedule: "0 5 * * 3"},
	})
	var got []string
	for _, p := range loadCustomPlaylists(dir) {
		got = append(got, p.RefreshSchedule)
	}
	want := []string{"0 3 * * 1", "0 3 * * 1", "0 3 * * *", "0 3 1 * *", "", "0 5 * * 3"}
	if !slices.Equal(got, want) {
		t.Fatalf("refresh schedules:\n got %q\nwant %q", got, want)
	}
}

// One refresh job per playlist that is switched on and has a refresh schedule.
func TestRefreshJobs(t *testing.T) {
	dir := t.TempDir()
	writePlaylists(t, dir, []CustomPlaylist{
		{ID: "custom-a", Name: "New Music Tamil", RefreshSchedule: "0 3 * * 0"},
		{ID: "custom-b", Name: "Top Weekly Videos Tamil", RefreshSchedule: "0 3 * * *"}, // switched off: no FLAGS
		{ID: "custom-c", Name: "Old Hits"},                                             // refresh: never
	})
	p := &Playlist{cfg: app.Config{WebDataDir: dir}}
	env := map[string]string{"CUSTOM_NEW_MUSIC_TAMIL_FLAGS": "--playlist custom-a", "CUSTOM_OLD_HITS_FLAGS": "--playlist custom-c"}
	jobs := p.RefreshJobs(env)
	if len(jobs) != 1 || jobs[0].Cron != "0 3 * * 0" || !strings.Contains(jobs[0].Name, "New Music Tamil") {
		t.Fatalf("jobs: %+v", jobs)
	}
}

func TestSaveRefreshSchedule(t *testing.T) {
	dir := t.TempDir()
	writePlaylists(t, dir, []CustomPlaylist{{ID: "custom-a", Name: "New Music Tamil", RefreshDays: 7}})
	p := &Playlist{cfg: app.Config{WebDataDir: dir}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/ui/custom-playlists/{id}/refresh-schedule", p.HandleSaveRefreshSchedule)
	post := func(id, body string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/ui/custom-playlists/"+id+"/refresh-schedule", strings.NewReader(body)))
		return w.Code
	}
	saved := func() CustomPlaylist { return loadCustomPlaylists(dir)[0] }

	if c := post("custom-a", `{"day":0,"hour":3,"minute":30}`); c != http.StatusOK || saved().RefreshSchedule != "30 3 * * 0" || saved().RefreshDays != 0 {
		t.Fatalf("weekly: %d %+v", c, saved())
	}
	if c := post("custom-a", `{"day":-2,"hour":3,"minute":30}`); c != http.StatusOK || saved().RefreshSchedule != "" {
		t.Fatalf("never: %d %+v", c, saved())
	}
	for _, tc := range []struct {
		id, body string
		code     int
	}{
		{"custom-a", `{"day":-1,"hour":25,"minute":0}`, http.StatusBadRequest},
		{"custom-a", `not json`, http.StatusBadRequest},
		{"custom-zz", `{"day":-1,"hour":3,"minute":0}`, http.StatusNotFound},
		{"custom-A", `{"day":-1,"hour":3,"minute":0}`, http.StatusBadRequest},
	} {
		if c := post(tc.id, tc.body); c != tc.code {
			t.Errorf("%s %s: %d, want %d", tc.id, tc.body, c, tc.code)
		}
	}
	if saved().RefreshSchedule != "" {
		t.Fatal("a refused request must not change the playlist")
	}
}

// A refresh marks its playlist busy from the moment its job fires, even while it waits behind
// another refresh, so the playlist's download waits for the new list.
func TestRefreshIsBusyWhileQueued(t *testing.T) {
	dir := t.TempDir()
	// No source data: the fetch fails at once, without the network.
	writePlaylists(t, dir, []CustomPlaylist{{ID: "custom-a", Name: "New Music Tamil", RefreshSchedule: "0 3 * * 0"}})
	p := &Playlist{cfg: app.Config{WebDataDir: dir}}
	job := p.RefreshJobs(map[string]string{"CUSTOM_NEW_MUSIC_TAMIL_FLAGS": "--playlist custom-a"})[0]

	p.refreshes.Lock() // another playlist's refresh is running
	done := make(chan struct{})
	go func() { job.Task(); close(done) }()
	time.Sleep(20 * time.Millisecond)
	if p.WaitRefresh("custom-a", 30*time.Millisecond) {
		t.Fatal("a queued refresh must hold its playlist's download")
	}
	p.refreshes.Unlock()
	<-done
	if !p.WaitRefresh("custom-a", time.Second) {
		t.Fatal("still busy after the refresh ended")
	}
}

// The Refresh button: the new list is saved, a schedule edited while YouTube is still answering is
// kept, and a second click meanwhile doesn't fetch the playlist twice.
func TestRefreshButton(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	// stands in for ytmusic_playlist.py: answers once the file "answer" exists
	script := "#!/bin/sh\necho fetch >> " + bin + "/fetches\nwhile [ ! -e " + bin + "/answer ]; do sleep 0.02; done\n" +
		`echo '{"name":"New Music Tamil","tracks":[{"title":"Love Birds","artist":"Hiphop Tamizha","videoId":"MIHwln-gH5A","source":"song"}]}'` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0755); err != nil {
		t.Fatal(err)
	}
	writePlaylists(t, dir, []CustomPlaylist{{ID: "custom-a", Name: "New Music Tamil", Source: "youtube_music",
		SourceURL: "https://music.youtube.com/playlist?list=PLabc", RefreshSchedule: "0 3 * * 0"}})

	p := &Playlist{cfg: app.Config{WebDataDir: dir}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{id}/refresh", p.HandleRefreshCustomPlaylist)
	mux.HandleFunc("POST /{id}/refresh-schedule", p.HandleSaveRefreshSchedule)
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return w
	}
	fetches := func() int {
		log, _ := os.ReadFile(filepath.Join(bin, "fetches"))
		return strings.Count(string(log), "fetch")
	}

	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- post("/custom-a/refresh", "") }()
	for i := 0; fetches() == 0 && i < 200; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- post("/custom-a/refresh", "") }()
	if c := post("/custom-a/refresh-schedule", `{"day":3,"hour":5,"minute":0}`).Code; c != http.StatusOK {
		t.Fatalf("saving the schedule: %d", c)
	}
	select {
	case w := <-second:
		if w.Code != http.StatusConflict {
			t.Errorf("second click: %d %s, want 409", w.Code, w.Body)
		}
	case <-time.After(3 * time.Second):
		t.Error("the second click waits instead of being refused")
	}
	if err := os.WriteFile(filepath.Join(bin, "answer"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	if w := <-first; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"track_count":1`) {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	if n := fetches(); n != 1 {
		t.Errorf("fetched %d times, want 1", n)
	}
	saved := loadCustomPlaylists(dir)[0]
	if saved.RefreshSchedule != "0 5 * * 3" {
		t.Errorf("the schedule saved during the refresh was lost: %q", saved.RefreshSchedule)
	}
	if time.Since(saved.LastFetched) > time.Minute {
		t.Errorf("last fetched: %v", saved.LastFetched)
	}
	cache, _ := os.ReadFile(filepath.Join(dir, "cache", "custom-a.json"))
	if !strings.Contains(string(cache), "Love Birds") {
		t.Errorf("the new list was not saved: %s", cache)
	}
	if c := post("/custom-zz/refresh", "").Code; c != http.StatusNotFound {
		t.Errorf("unknown playlist: %d, want 404", c)
	}
}

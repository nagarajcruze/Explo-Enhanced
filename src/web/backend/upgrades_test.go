package backend

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"explo/src/config"
	"explo/src/upgrade"
)

func TestNeverList(t *testing.T) {
	s := &Server{cfg: config.ServerConfig{WebDataDir: t.TempDir()}}
	set := func(body string) int {
		w := httptest.NewRecorder()
		s.handleSetNever(w, httptest.NewRequest("POST", "/api/ui/upgrades/never", strings.NewReader(body)))
		return w.Code
	}
	if code := set(`{"path":"My Mix/Hukum.opus","never":true}`); code != http.StatusNoContent {
		t.Fatalf("set never: %d", code)
	}
	for _, bad := range []string{`{"path":"../../etc/passwd","never":true}`, `{"path":"/etc/passwd","never":true}`, `not json`} {
		if code := set(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
	w := httptest.NewRecorder()
	s.handleGetUpgrades(w, httptest.NewRequest("GET", "/api/ui/upgrades", nil))
	var got struct {
		State upgrade.State `json:"state"`
		Never []string      `json:"never"`
	}
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil || len(got.Never) != 1 || got.Never[0] != "My Mix/Hukum.opus" {
		t.Fatalf("get: %v %+v", err, got)
	}
	if set(`{"path":"My Mix/Hukum.opus","never":false}`) != http.StatusNoContent {
		t.Fatal("allow again")
	}
	if never, _ := upgrade.LoadNever(s.cfg.WebDataDir); never["My Mix/Hukum.opus"] {
		t.Fatal("still never")
	}
}

func TestQualityShowsProblemsAndCounts(t *testing.T) {
	data := t.TempDir()
	s := &Server{cfg: config.ServerConfig{WebDataDir: data}}
	report := `{"folder":"/music","files":{
		"/music/a.flac":{"path":"/music/a.flac","verdict":"real"},
		"/music/b.flac":{"path":"/music/b.flac","verdict":"real"},
		"/music/c.flac":{"path":"/music/c.flac","verdict":"lossy","cutKHz":16.5,"dropDB":48}}}`
	if err := os.WriteFile(filepath.Join(data, "quality.json"), []byte(report), 0644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.handleGetQuality(w, httptest.NewRequest("GET", "/api/ui/quality", nil))
	var got struct {
		Folder   string            `json:"folder"`
		Counts   map[string]int    `json:"counts"`
		Problems []upgrade.Quality `json:"problems"`
	}
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Folder != "/music" || got.Counts["real"] != 2 || got.Counts["lossy"] != 1 || len(got.Problems) != 1 || got.Problems[0].CutKHz != 16.5 {
		t.Fatalf("%+v", got)
	}
}

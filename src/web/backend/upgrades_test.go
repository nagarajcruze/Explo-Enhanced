package backend

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

package run

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQualityRunNeedsARealFolder(t *testing.T) {
	file := filepath.Join(t.TempDir(), "song.flac")
	_ = os.WriteFile(file, nil, 0644)
	mr := &ManualRun{}
	for _, folder := range []string{"", "music/Anirudh", "/no/such/folder", file, "--config=/etc/passwd"} {
		body := url.Values{"mode": {"quality"}, "folder": {folder}}.Encode()
		r := httptest.NewRequest("POST", "/api/ui/upgrades/run", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mr.HandleUpgradeRun(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("folder %q: %d, want 400", folder, w.Code)
		}
	}
}

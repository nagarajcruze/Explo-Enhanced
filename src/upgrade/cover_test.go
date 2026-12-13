package upgrade

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// picture writes a size x size image (png or jpg by extension).
func picture(t *testing.T, path string, size int) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("color=red:s=%dx%d", size, size),
		"-frames:v", "1", path).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

// coverWidth is the width of a file's embedded picture, 0 for none.
func coverWidth(t *testing.T, path string) int {
	t.Helper()
	out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=width", "-of", "csv=p=0", path).Output()
	w, _ := strconv.Atoi(strings.TrimSpace(strings.Split(string(out), "\n")[0]))
	return w
}

// upgradeHukum runs one upgrade of Hukum with the given Soulseek FLAC, after prepare has set up the
// old song's folder, and returns the new FLAC's path.
func upgradeHukum(t *testing.T, flac, mbFixture string, prepare func(w *world)) (*world, string) {
	w := newWorld(t, map[string]string{hukumFLAC: flac}, mbFixture)
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	prepare(w)
	w.library(t)
	w.play(t, hukumOpus, 5, false)
	st, err := w.up.Upgrade("")
	if err != nil || len(st.History) != 1 {
		t.Fatalf("upgrade: %v %+v", err, st.Failures)
	}
	return w, filepath.Join(w.up.Cfg.Dir, st.History[0].To)
}

func TestUpgradeTakesTheOldFoldersCover(t *testing.T) {
	flac := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, flac, 1, 207)
	_, got := upgradeHukum(t, flac, "", func(w *world) {
		picture(t, filepath.Join(w.music, filepath.Dir(hukumOpus), "cover.jpg"), 64)
	})
	if coverWidth(t, got) != 64 {
		t.Fatalf("the FLAC should carry the old folder's cover.jpg, width %d", coverWidth(t, got))
	}
}

func TestUpgradeKeepsTheFLACsOwnCover(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "plain.flac")
	song(t, plain, 1, 207)
	art := filepath.Join(t.TempDir(), "art.png")
	picture(t, art, 32)
	flac := filepath.Join(t.TempDir(), "hukum.flac")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", plain, "-i", art, "-map", "0:a", "-map", "1:v", "-c", "copy",
		"-disposition:v:0", "attached_pic", flac).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	_, got := upgradeHukum(t, flac, "hukum", func(w *world) {
		picture(t, filepath.Join(w.music, filepath.Dir(hukumOpus), "cover.jpg"), 64)
	})
	if coverWidth(t, got) != 32 {
		t.Fatalf("the FLAC's own picture should stay, width %d", coverWidth(t, got))
	}
}

func TestUpgradeTakesTheReleaseCoverFromCoverArtArchive(t *testing.T) {
	art := filepath.Join(t.TempDir(), "front.jpg")
	picture(t, art, 48)
	var asked string
	caa := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		http.ServeFile(rw, r, art)
	}))
	t.Cleanup(caa.Close)
	old := coverArtArchive
	coverArtArchive = caa.URL
	t.Cleanup(func() { coverArtArchive = old })

	flac := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, flac, 1, 207)
	_, got := upgradeHukum(t, flac, "hukum", func(*world) {})
	if coverWidth(t, got) != 48 || !strings.HasPrefix(asked, "/release/") || !strings.HasSuffix(asked, "/front-500") {
		t.Fatalf("the release's cover should be added: width %d, asked %q", coverWidth(t, got), asked)
	}
}

func TestUpgradeRunGivesEarlierUpgradesACover(t *testing.T) {
	flac := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, flac, 1, 207)
	w, got := upgradeHukum(t, flac, "", func(*world) {}) // no cover anywhere, no MusicBrainz match
	if coverWidth(t, got) != 0 {
		t.Fatal("no cover was to be found")
	}
	picture(t, filepath.Join(w.music, filepath.Dir(hukumOpus), "cover.jpg"), 64)
	before := w.nd.song(filepath.Join("Upgraded", st0(t, w).History[0].To))
	if _, err := w.up.Upgrade(""); err != nil {
		t.Fatal(err)
	}
	if coverWidth(t, got) != 64 {
		t.Fatal("the next run should add the cover found since")
	}
	if after := w.nd.byID(before.id); after == nil || after.plays != 5 {
		t.Fatalf("the song must keep its ID and plays: %+v", after)
	}
}

func st0(t *testing.T, w *world) *State {
	st, err := LoadState(w.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

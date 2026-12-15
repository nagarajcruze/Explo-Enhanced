package upgrade

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"explo/src/client"
	"explo/src/downloader"
	"explo/src/musicbrainz"
	"explo/src/util"
)

const (
	hukumOpus = "My Replay Mix/Hukum - Thalaivar Alappara.opus"
	hukumFLAC = `@@music\Anirudh Ravichander\Jailer (2023)\05 - Hukum - Thalaivar Alappara.flac`
	hukumMBID = "43200bd5-ae7b-48a5-815d-ffca37d6c466"
)

var hukumTags = []string{"title=Hukum - Thalaivar Alappara", "artist=Anirudh Ravichander", "album=Jailer"}

type world struct {
	up      *Upgrader
	nd      *fakeNavidrome
	music   string // Navidrome's music folder = Explo's DOWNLOAD_DIR
	slskd   string
	dataDir string
	peer    *peerLog // what Soulseek was asked
}

// newWorld: Explo's downloads in a Navidrome library, a Soulseek peer sharing share, and
// MusicBrainz answering with mbFixture ("" = no match).
func newWorld(t *testing.T, share map[string]string, mbFixture string) *world {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	client.ScanPoll, downloader.LosslessPoll = 10*time.Millisecond, 10*time.Millisecond
	w := &world{music: t.TempDir(), slskd: t.TempDir(), dataDir: t.TempDir()}
	fpcalc := fakeFpcalc(t)
	mb := musicbrainz.New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	body := []byte(`{"recordings":[]}`)
	if mbFixture != "" {
		var err error
		if body, err = os.ReadFile("../musicbrainz/testdata/" + mbFixture + ".json"); err != nil {
			t.Fatal(err)
		}
	}
	mbSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { _, _ = rw.Write(body) }))
	t.Cleanup(mbSrv.Close)
	mb.BaseURL = mbSrv.URL
	w.up = &Upgrader{
		Cfg: Config{Root: w.music, Dir: filepath.Join(w.music, "Upgraded"), DataDir: w.dataDir,
			MinPlays: 3, Starred: true, MaxPerRun: 5, TrashDays: 14, Fpcalc: fpcalc},
		MB: mb, ScanTimeout: 10 * time.Second,
	}
	w.up.Slskd, w.peer = fakeSoulseek(t, w.slskd, share)
	return w
}

// library scans the music folder once the test has put its files there.
func (w *world) library(t *testing.T) {
	w.nd, w.up.Lib = newFakeNavidrome(t, w.music)
}

func (w *world) play(t *testing.T, rel string, plays int, starred bool) *ndSong {
	s := w.nd.song(rel)
	if s == nil {
		t.Fatalf("%s not in the library", rel)
	}
	s.plays, s.starred = plays, starred
	return s
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestUpgradeReplacesAndKeepsTheSong(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207, "title=Hukum – Thalaivar Alappara", "artist=Anirudh Ravichander", "album=Jailer", "track=5")
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	before := w.play(t, hukumOpus, 5, false)

	st, err := w.up.Upgrade("")
	if err != nil {
		t.Fatal(err)
	}
	newRel := filepath.Join("Upgraded", "Anirudh Ravichander", "Jailer", "05 - Hukum - Thalaivar Alappara.flac")
	if exists(filepath.Join(w.music, hukumOpus)) || !exists(filepath.Join(w.music, newRel)) {
		t.Fatalf("the opus should be replaced by %s", newRel)
	}
	after := w.nd.byID(before.id)
	if after == nil || after.missing || after.path != newRel || after.plays != 5 {
		t.Fatalf("the song's ID must follow the file with its plays, got %+v", after)
	}
	if after.tags["musicbrainz_trackid"] != hukumMBID || after.tags["album_artist"] != "Anirudh Ravichander" || after.tags["title"] != "Hukum - Thalaivar Alappara" {
		t.Fatalf("FLAC tags: %v", after.tags)
	}
	if len(st.History) != 1 || st.History[0].Plays != 5 || len(st.Songs) != 0 || !exists(st.History[0].Trash) {
		t.Fatalf("state: %+v", st)
	}
	if !exists(filepath.Join(w.up.TrashDir(), ".ndignore")) {
		t.Fatal("Navidrome must not see the trash")
	}
	if entries, _ := os.ReadDir(w.slskd); len(entries) != 0 {
		t.Fatal("the Soulseek download should be cleaned up")
	}
	// The dashboard file has it.
	saved, _ := LoadState(w.dataDir)
	if len(saved.History) != 1 {
		t.Fatal("upgrades.json not written")
	}
}

func TestUpgradeRefusesAnotherRecording(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "other.flac")
	song(t, peer, 2, 207) // same title and length on Soulseek, different audio (another version)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	before := w.play(t, hukumOpus, 5, false)

	st, _ := w.up.Upgrade("")
	if !exists(filepath.Join(w.music, hukumOpus)) || exists(w.up.Cfg.Dir) {
		t.Fatal("nothing may change")
	}
	if f := st.Failures[hukumOpus]; !strings.Contains(f.Reason, "another recording") {
		t.Fatalf("failure reason: %q", f.Reason)
	}
	// Every search finds it again (artist, album, title alone); it is downloaded once.
	if d := w.peer.Downloads(); len(d) != 1 {
		t.Fatalf("a refused file must not be downloaded again: %q", d)
	}
	if s := w.nd.byID(before.id); s.missing || s.path != hukumOpus {
		t.Fatal("library song must be untouched")
	}
	// Asked for by name, its error (sent as a notification) says which song and why.
	if _, err := w.up.Upgrade(hukumOpus); err == nil || !strings.HasPrefix(err.Error(), "Hukum") || !strings.Contains(err.Error(), "another recording") {
		t.Fatalf("one song: %v", err)
	}
	// Failed songs wait a week before another try.
	st, _ = w.up.Stats()
	if st.Songs[0].Status != StatusFailed {
		t.Fatalf("status %s, want failed", st.Songs[0].Status)
	}
}

func TestUpgradePutsBackWhenNavidromeLosesTheID(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	before := w.play(t, hukumOpus, 5, false)
	w.nd.keepMoves = false

	st, _ := w.up.Upgrade("")
	if !strings.Contains(st.Failures[hukumOpus].Reason, "old file put back") {
		t.Fatalf("failure: %+v", st.Failures)
	}
	if !exists(filepath.Join(w.music, hukumOpus)) {
		t.Fatal("old file must be back")
	}
	if matches, _ := filepath.Glob(filepath.Join(w.up.Cfg.Dir, "*", "*", "*.flac")); len(matches) != 0 {
		t.Fatalf("FLAC must be removed: %v", matches)
	}
	if s := w.nd.byID(before.id); s.missing || s.plays != 5 {
		t.Fatalf("the song must be back with its plays: %+v", s)
	}
}

func TestUpgradeWithoutMusicBrainzUsesTheFilesOwnTags(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207, "album=Jailer", "track=5/8")
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 0, true) // starred, never played

	st, err := w.up.Upgrade("")
	if err != nil || len(st.History) != 1 {
		t.Fatalf("%v %+v", err, st)
	}
	if want := filepath.Join("Anirudh Ravichander", "Jailer", "05 - Hukum - Thalaivar Alappara.flac"); st.History[0].To != want {
		t.Fatalf("to %s, want %s", st.History[0].To, want)
	}
	if st.History[0].MBID != "" {
		t.Fatal("no MusicBrainz match: no ID")
	}
}

func TestStatsStatuses(t *testing.T) {
	w := newWorld(t, nil, "")
	files := map[string][]string{
		"Mix/Played.opus":     {"title=Played Song", "artist=A", "album=Film One"},
		"Mix/Twice.opus":      {"title=Twice Song", "artist=A", "album=Film Two"},
		"Mix/Kept Video.opus": {"title=Kept Video", "artist=Some Channel"},
		"Mix/Flac.flac":       {"title=Flac Song", "artist=A", "album=Film Three"},
		"Mix/Never.opus":      {"title=Never Song", "artist=A", "album=Film Four"},
		"Mix A/Twin.opus":     {"title=Twin", "artist=A", "album=Film Five"},
		"Mix B/Twin.opus":     {"title=Twin", "artist=A", "album=Film Five"},
	}
	for rel, tags := range files {
		song(t, filepath.Join(w.music, rel), 3, 20, tags...)
	}
	w.library(t)
	w.play(t, "Mix/Played.opus", 3, false)
	w.play(t, "Mix/Twice.opus", 2, false)
	w.play(t, "Mix/Kept Video.opus", 9, true)
	w.play(t, "Mix/Never.opus", 9, false)
	if err := SaveNever(w.dataDir, map[string]bool{"Mix/Never.opus": true}); err != nil {
		t.Fatal(err)
	}

	st, err := w.up.Stats()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Mix/Played.opus": StatusEligible, "Mix/Twice.opus": StatusWaiting, "Mix/Kept Video.opus": StatusNoAlbum,
		"Mix/Flac.flac": StatusLossless, "Mix/Never.opus": StatusNever, "Mix A/Twin.opus": StatusAmbiguous, "Mix B/Twin.opus": StatusAmbiguous}
	for _, s := range st.Songs {
		if s.Status != want[s.Path] {
			t.Errorf("%s: %s, want %s (%s)", s.Path, s.Status, want[s.Path], s.Note)
		}
	}
	if len(st.Songs) != len(want) {
		t.Errorf("%d songs, want %d", len(st.Songs), len(want))
	}
	if _, err := w.up.Upgrade("Mix/Kept Video.opus"); err == nil {
		t.Error("a kept video can't be upgraded, even when asked")
	}

	// With "Report Real Path" on, the path tells the twins apart.
	w.nd.realPath = true
	st, _ = w.up.Stats()
	for _, s := range st.Songs {
		if strings.Contains(s.Path, "Twin") && s.Status != StatusWaiting {
			t.Errorf("%s: %s, want waiting", s.Path, s.Status)
		}
	}
}

func TestUpgradeSaysWhenSlskdDirIsWrong(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 5, false)
	w.up.Slskd.Cfg.SlskdDir = t.TempDir() // not where slskd saves

	st, _ := w.up.Upgrade("")
	if r := st.Failures[hukumOpus].Reason; !strings.Contains(r, "SLSKD_DIR") {
		t.Fatalf("reason %q should point at SLSKD_DIR", r)
	}
	if !exists(filepath.Join(w.music, hukumOpus)) {
		t.Fatal("old file must stay")
	}
}

// A Navidrome that drops the song when the FLAC is retagged in place: the old tags go back,
// the song keeps its ID, and the upgrade stands without MusicBrainz tags.
func TestUpgradeKeepsOldTagsWhenRetagLosesTheSong(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	before := w.play(t, hukumOpus, 5, false)
	w.nd.loseRetag = true

	st, err := w.up.Upgrade("")
	if err != nil || len(st.History) != 1 {
		t.Fatalf("%v %+v", err, st.Failures)
	}
	if !strings.Contains(st.History[0].Note, "kept the old tags") || st.History[0].MBID != "" {
		t.Fatalf("history: %+v", st.History[0])
	}
	s := w.nd.byID(before.id)
	if s.missing || s.suffix != "flac" || s.plays != 5 || s.tags["musicbrainz_trackid"] != "" {
		t.Fatalf("song: %+v", s)
	}
}

func TestUpgradeNeverOverwritesALibrarySong(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	mine := filepath.Join(w.up.Cfg.Dir, "Anirudh Ravichander", "Jailer", "05 - Hukum - Thalaivar Alappara.flac")
	song(t, mine, 9, 207, "title=Hukum - Thalaivar Alappara", "artist=Anirudh Ravichander", "album=Jailer") // already there
	w.library(t)
	w.play(t, hukumOpus, 5, false)
	info, _ := os.Stat(mine)

	st, _ := w.up.Upgrade("")
	if r := st.Failures[hukumOpus].Reason; !strings.Contains(r, "already exists") {
		t.Fatalf("reason %q", r)
	}
	if after, _ := os.Stat(mine); !after.ModTime().Equal(info.ModTime()) || !exists(filepath.Join(w.music, hukumOpus)) {
		t.Fatal("nothing may change")
	}
}

func TestEmptyTrash(t *testing.T) {
	u := &Upgrader{Cfg: Config{Root: t.TempDir(), TrashDays: 14}}
	old := time.Now().AddDate(0, 0, -15).Format("2006-01-02")
	recent := time.Now().AddDate(0, 0, -13).Format("2006-01-02")
	for _, d := range []string{old, recent, "not-a-date"} {
		song(t, filepath.Join(u.TrashDir(), d, "Mix", "a.opus"), 1, 1)
	}
	u.emptyTrash()
	if exists(filepath.Join(u.TrashDir(), old)) || !exists(filepath.Join(u.TrashDir(), recent)) || !exists(filepath.Join(u.TrashDir(), "not-a-date")) {
		t.Fatal("only days older than TrashDays go")
	}
}

package upgrade

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"explo/src/client"
	"explo/src/config"
	"explo/src/musicbrainz"
	"explo/src/util"
)

func randomPrint(seed int64, n int) []uint32 {
	r := rand.New(rand.NewSource(seed))
	fp := make([]uint32, n)
	for i := range fp {
		fp[i] = r.Uint32()
	}
	return fp
}

func TestBitErrorRate(t *testing.T) {
	r := randomPrint(1, 300)
	a := r[:100]
	near := func(x, want float64) bool { return x > want-0.08 && x < want+0.08 }
	for _, tc := range []struct {
		name string
		b    []uint32
		same bool
	}{
		{"the same print", r[:100], true},
		{"half of it overlapping", r[50:150], true},  // overlap of exactly half counts
		{"under half overlapping", r[60:160], false}, // 40 of 100: too little to judge
		{"a short clip inside", r[20:70], true},      // half of the shorter print
		{"another song", randomPrint(2, 100), false},
	} {
		ber := bitErrorRate(a, tc.b)
		if tc.same && ber != 0 || !tc.same && !near(ber, 0.5) {
			t.Errorf("%s: %.3f", tc.name, ber)
		}
	}
	if bitErrorRate(r[:200], r[80:280]) != 0 || bitErrorRate(r[80:280], r[:200]) != 0 {
		t.Error("80 items (10 s) apart, either way, is the furthest shift tried")
	}
	if ber := bitErrorRate(r[:200], r[81:281]); ber < 0.3 {
		t.Errorf("81 items apart is beyond the shifts tried: %.3f", ber)
	}
}

func TestFingerprintNeedsAPrint(t *testing.T) {
	dir := t.TempDir()
	for name, out := range map[string]string{"empty": `{"fingerprint":[]}`, "garbage": `not json`} {
		script := filepath.Join(dir, name)
		if err := os.WriteFile(script, []byte("#!/bin/sh\necho '"+out+"'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := fingerprint(script, "x.flac"); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestFinalTags(t *testing.T) {
	old := map[string]string{"title": "Hukum - Thalaivar Alappara", "artist": "Anirudh Ravichander", "album": "Jailer"}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range old {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	m := &musicbrainz.Match{RecordingID: "rec", ReleaseID: "rel", ArtistID: "art", AlbumArtistID: "aart", ReleaseGroupID: "rg",
		ReleaseTrackID: "rt", Album: "Jailer (Original Motion Picture Soundtrack)", AlbumArtist: "Anirudh Ravichander", TrackNumber: 5, DiscNumber: 2, DiscTotal: 2}
	cases := []struct {
		name       string
		old, flac  map[string]string
		m          *musicbrainz.Match
		wantTrack  string
		wantDisc   string
		wantAlbum  string
		wantArtist string // album artist
	}{
		{"MusicBrainz", old, nil, m, "5", "2", "Jailer (Original Motion Picture Soundtrack)", "Anirudh Ravichander"},
		{"one disc: no disc tag", old, nil, &musicbrainz.Match{RecordingID: "r", TrackNumber: 5, DiscNumber: 1, DiscTotal: 1}, "5", "", "Jailer", "Anirudh Ravichander"},
		{"no track number on MusicBrainz", with("track", "3"), nil, &musicbrainz.Match{RecordingID: "r"}, "3", "", "Jailer", "Anirudh Ravichander"},
		{"track 1, disc 1 of 2", with("track", "4"), nil, &musicbrainz.Match{RecordingID: "r", TrackNumber: 1, DiscNumber: 1, DiscTotal: 2}, "1", "1", "Jailer", "Anirudh Ravichander"},
		{"no disc position", old, nil, &musicbrainz.Match{RecordingID: "r", DiscNumber: 0, DiscTotal: 2}, "", "", "Jailer", "Anirudh Ravichander"},
		{"no match: album artist is the artist", old, nil, nil, "", "", "Jailer", "Anirudh Ravichander"},
		{"no match: own album artist kept", with("album_artist", "Various Artists"), nil, nil, "", "", "Jailer", "Various Artists"},
		{"no match: FLAC's track from the same album", old, map[string]string{"album": "Jailer", "track": "5/8"}, nil, "5/8", "", "Jailer", "Anirudh Ravichander"},
		{"no match: FLAC from another album", old, map[string]string{"album": "Jailer 2", "track": "5"}, nil, "", "", "Jailer", "Anirudh Ravichander"},
		{"no match: own track number wins", with("track", "3"), map[string]string{"album": "Jailer", "track": "5"}, nil, "3", "", "Jailer", "Anirudh Ravichander"},
		{"no match: own track 1 wins", with("track", "1"), map[string]string{"album": "Jailer", "track": "5"}, nil, "1", "", "Jailer", "Anirudh Ravichander"},
		{"no match: FLAC track 0", old, map[string]string{"album": "Jailer", "track": "0"}, nil, "", "", "Jailer", "Anirudh Ravichander"},
		{"no match, no album: no FLAC track", with("album", ""), map[string]string{"album": "", "track": "5"}, nil, "", "", "", "Anirudh Ravichander"},
	}
	for _, tc := range cases {
		got := finalTags(tc.old, tc.flac, "Anirudh Ravichander", tc.m)
		if got["track"] != tc.wantTrack || got["disc"] != tc.wantDisc || got["album"] != tc.wantAlbum || got["album_artist"] != tc.wantArtist {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	got := finalTags(old, nil, "Anirudh Ravichander", m)
	for k, v := range map[string]string{"musicbrainz_trackid": "rec", "musicbrainz_albumid": "rel", "musicbrainz_artistid": "art",
		"musicbrainz_albumartistid": "aart", "musicbrainz_releasegroupid": "rg", "musicbrainz_releasetrackid": "rt", "title": "Hukum - Thalaivar Alappara"} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if old["musicbrainz_trackid"] != "" {
		t.Error("the old tags must not change")
	}
}

func TestClassify(t *testing.T) {
	u := &Upgrader{Cfg: Config{MinPlays: 3, Starred: true}}
	none := map[string]Failure{}
	for _, tc := range []struct {
		name     string
		cfg      Config
		s        Song
		failures map[string]Failure
		want     string
	}{
		{"3 plays", u.Cfg, Song{Path: "a", Album: "X", Plays: 3}, none, StatusEligible},
		{"2 plays", u.Cfg, Song{Path: "a", Album: "X", Plays: 2}, none, StatusWaiting},
		{"starred", u.Cfg, Song{Path: "a", Album: "X", Starred: true}, none, StatusEligible},
		{"starred, but stars don't count", Config{MinPlays: 3}, Song{Path: "a", Album: "X", Starred: true}, none, StatusWaiting},
		{"1 play is enough when set so", Config{MinPlays: 1}, Song{Path: "a", Album: "X", Plays: 1}, none, StatusEligible},
		{"plays don't count (0)", Config{MinPlays: 0, Starred: true}, Song{Path: "a", Album: "X", Plays: 50}, none, StatusWaiting},
		{"failed yesterday", u.Cfg, Song{Path: "a", Album: "X", Plays: 9}, map[string]Failure{"a": {At: time.Now().Add(-24 * time.Hour)}}, StatusFailed},
		{"failed 8 days ago: try again", u.Cfg, Song{Path: "a", Album: "X", Plays: 9}, map[string]Failure{"a": {At: time.Now().Add(-8 * 24 * time.Hour)}}, StatusEligible},
		{"another song failed", u.Cfg, Song{Path: "a", Album: "X", Plays: 9}, map[string]Failure{"b": {At: time.Now()}}, StatusEligible},
	} {
		up := &Upgrader{Cfg: tc.cfg}
		if got := up.classify(tc.s, "opus", nil, tc.failures); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestEligibleOrder(t *testing.T) {
	songs := []Song{
		{Path: "few", Status: StatusEligible, Plays: 3},
		{Path: "waiting", Status: StatusWaiting, Plays: 99},
		{Path: "many", Status: StatusEligible, Plays: 12},
		{Path: "starred", Status: StatusEligible, Plays: 0, Starred: true},
		{Path: "mid", Status: StatusEligible, Plays: 5},
	}
	paths := func(ss []Song) string {
		var p []string
		for _, s := range ss {
			p = append(p, s.Path)
		}
		return strings.Join(p, ",")
	}
	if got := paths(eligible(songs, 0)); got != "starred,many,mid,few" {
		t.Errorf("all: %s", got)
	}
	if got := paths(eligible(songs, 2)); got != "starred,many" {
		t.Errorf("two: %s", got)
	}
	if got := paths(eligible(songs, 1)); got != "starred" {
		t.Errorf("one: %s", got)
	}
	if got := paths(eligible(songs, 4)); got != "starred,many,mid,few" {
		t.Errorf("exactly as many as allowed: %s", got)
	}
}

func TestPickAndRecord(t *testing.T) {
	st := &State{Failures: map[string]Failure{}, Songs: []Song{
		{Path: "Mix/a.opus", Status: StatusWaiting}, {Path: "Mix/b.opus", Status: StatusNoAlbum}, {Path: "Mix/c.opus", Status: StatusEligible}}}
	if s, err := pick(st.Songs, "Mix/a.opus"); err != nil || s.Path != "Mix/a.opus" {
		t.Errorf("a waiting song can be upgraded when asked: %v %v", s, err)
	}
	if _, err := pick(st.Songs, "Mix/b.opus"); err == nil {
		t.Error("no album: never")
	}
	if _, err := pick(st.Songs, "Mix/z.opus"); err == nil {
		t.Error("not a download")
	}
	st.record(st.Songs[0], Upgrade{}, os.ErrNotExist)
	if st.Songs[0].Status != StatusFailed || st.Songs[2].Status != StatusEligible || st.Failures["Mix/a.opus"].Reason == "" {
		t.Errorf("failure recorded on the wrong song: %+v", st.Songs)
	}
	st.record(st.Songs[2], Upgrade{From: "Mix/c.opus"}, nil)
	if len(st.Songs) != 2 || len(st.History) != 1 || st.Songs[1].Path != "Mix/b.opus" {
		t.Errorf("upgraded song must leave the list: %+v", st.Songs)
	}
}

func TestSkipDir(t *testing.T) {
	u := &Upgrader{Cfg: Config{Root: "/music/explo", Dir: "/music/explo/Upgraded"}}
	for path, want := range map[string]bool{
		"/music/explo": false, "/music/explo/": false, "/music/explo/My Mix": false,
		"/music/explo/Upgraded": true, "/music/explo/.explo-trash": true, "/music/explo/.cache": true,
	} {
		if got := u.skipDir(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestRemoveEmptyDirs(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "Anirudh Ravichander", "Jailer")
	kept := filepath.Join(root, "Kept", "Album")
	for _, d := range []string{deep, kept} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Kept", "song.flac"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	removeEmptyDirs(deep, root)
	removeEmptyDirs(kept, root)
	if exists(filepath.Join(root, "Anirudh Ravichander")) || !exists(root) {
		t.Error("empty folders up to the root go, the root stays")
	}
	if exists(kept) || !exists(filepath.Join(root, "Kept")) {
		t.Error("stop at a folder with files")
	}
	outside := t.TempDir()
	removeEmptyDirs(outside, root)
	if !exists(outside) {
		t.Error("never outside the root")
	}
}

// find: which library song is this file? Only a certain one.
func TestFind(t *testing.T) {
	lib := []map[string]any{
		{"id": "a", "title": "Rowdy Baby", "artist": "Dhanush, Dhee", "album": "Maari 2", "duration": 283, "suffix": "opus", "path": "x/Mix A/Rowdy Baby.opus"},
		{"id": "b", "title": "Rowdy Baby", "artist": "Dhanush, Dhee", "album": "Maari 2", "duration": 284, "suffix": "opus", "path": "x/Mix B/Rowdy Baby.opus"},
		{"id": "c", "title": "Rowdy Baby", "artist": "Yuvan Shankar Raja", "album": "Maari 2", "duration": 283, "suffix": "opus", "path": "y"},
	}
	cases := []struct {
		name, path, artist string
		seconds            int
		songs              []map[string]any
		want, status, note string
	}{
		{"the artist settles it", "Mix A/Rowdy Baby.opus", "Yuvan Shankar Raja", 283, lib, "c", "", ""},
		{"then the real path", "Mix B/Rowdy Baby.opus", "Dhanush, Dhee", 283, lib, "b", "", ""},
		{"no way to tell", "Mix C/Rowdy Baby.opus", "Dhanush, Dhee", 283, lib, "", StatusAmbiguous, "2 library songs fit"},
		{"2 s apart is the same file", "Mix A/Rowdy Baby.opus", "Dhanush, Dhee", 285, lib[:1], "a", "", ""},
		{"3 s apart is not", "Mix A/Rowdy Baby.opus", "Dhanush, Dhee", 286, lib[:1], "", StatusNotInLibrary,
			`Navidrome's "Rowdy Baby" differs: length 283 s (file: 286 s)`},
		{"another format", "Mix A/Rowdy Baby.mp3", "Dhanush, Dhee", 283, lib[:1], "", StatusNotInLibrary, "format opus (file: mp3)"},
		{"another album", "Mix A/Rowdy Baby.opus", "Dhanush, Dhee", 283,
			[]map[string]any{{"id": "d", "title": "Rowdy Baby", "album": "Maari", "duration": 283, "suffix": "opus"}},
			"", StatusNotInLibrary, `album "Maari" (file: "Maari 2")`},
		{"the closest one is described", "Mix A/Rowdy Baby.opus", "Dhanush, Dhee", 283,
			[]map[string]any{
				{"id": "e", "title": "Rowdy Baby", "album": "Maari", "duration": 200, "suffix": "mp3"},
				{"id": "f", "title": "Rowdy Baby", "album": "Maari 2", "duration": 250, "suffix": "opus"},
			}, "", StatusNotInLibrary, `differs: length 250 s (file: 283 s)`},
		{"no song with the title", "Mix A/Rowdy Baby.opus", "Dhanush, Dhee", 283,
			[]map[string]any{{"id": "g", "title": "Rowdy Baby (Remix)", "album": "Maari 2", "duration": 283, "suffix": "opus"}},
			"", StatusNotInLibrary, `Navidrome has no song titled "Rowdy Baby" (not scanned yet?)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := &Upgrader{Lib: stubLibrary(t, tc.songs)}
			got, status, note := u.find(Song{Path: tc.path, Title: "Rowdy Baby", Artist: tc.artist, Album: "Maari 2", Seconds: tc.seconds})
			switch {
			case tc.want == "" && (got != nil || status != tc.status):
				t.Fatalf("got %v %s, want none (%s)", got, status, tc.status)
			case tc.want != "" && (got == nil || got.ID != tc.want):
				t.Fatalf("got %v %s, want %s", got, status, tc.want)
			case !strings.Contains(note, tc.note):
				t.Fatalf("note %q, want %q", note, tc.note)
			}
		})
	}
}

// stubLibrary answers every search with songs.
func stubLibrary(t *testing.T, songs []map[string]any) *client.Subsonic {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSubsonic(w, map[string]any{"searchResult3": map[string]any{"song": songs}})
	}))
	t.Cleanup(srv.Close)
	return client.NewSubsonic(config.ClientConfig{URL: srv.URL}, util.NewHttp(util.HttpClientConfig{Timeout: 5}))
}

func writeSubsonic(w http.ResponseWriter, body map[string]any) {
	body["status"] = "ok"
	_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": body})
}

// The FLAC may be up to 3 s longer or shorter than the song; 4 s is another cut.
func TestUpgradeLengthRule(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		ok      bool
	}{{210, true}, {211, false}} {
		peer := filepath.Join(t.TempDir(), "hukum.flac")
		song(t, peer, 1, tc.seconds)
		w := newWorld(t, map[string]string{hukumFLAC: peer}, "")
		song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
		w.library(t)
		w.play(t, hukumOpus, 5, false)
		st, _ := w.up.Upgrade("")
		if got := len(st.History) == 1; got != tc.ok {
			t.Errorf("%d s FLAC for a 207 s song: upgraded %v, want %v (%+v)", tc.seconds, got, tc.ok, st.Failures)
		}
	}
}

// "Upgrade now" works below the play threshold.
func TestUpgradeNowBelowThreshold(t *testing.T) {
	peer := filepath.Join(t.TempDir(), "hukum.flac")
	song(t, peer, 1, 207)
	w := newWorld(t, map[string]string{hukumFLAC: peer}, "")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 1, false)
	if st, _ := w.up.Stats(); st.Songs[0].Status != StatusWaiting {
		t.Fatalf("status %s", st.Songs[0].Status)
	}
	st, err := w.up.Upgrade(hukumOpus)
	if err != nil || len(st.History) != 1 {
		t.Fatalf("%v %+v", err, st.Failures)
	}
}

// Covers, hidden half-written files and other non-songs are not downloads; formats come from the audio.
func TestStatsListsOnlySongs(t *testing.T) {
	w := newWorld(t, nil, "")
	song(t, filepath.Join(w.music, "Mix", "Song.opus"), 3, 10, "title=Song", "artist=A", "album=Film")
	song(t, filepath.Join(w.music, "Mix", "Other.m4a"), 4, 10, "title=Other", "artist=A", "album=Film")
	song(t, filepath.Join(w.music, "Mix", ".explo-half.opus"), 5, 10, "title=Half", "artist=A", "album=Film")
	if err := os.WriteFile(filepath.Join(w.music, "Mix", "cover.jpg"), []byte("jpeg"), 0644); err != nil {
		t.Fatal(err)
	}
	w.library(t)
	st, err := w.up.Stats()
	if err != nil {
		t.Fatal(err)
	}
	formats := map[string]string{}
	for _, s := range st.Songs {
		formats[s.Path] = s.Format
	}
	if len(formats) != 2 || formats[filepath.Join("Mix", "Song.opus")] != "opus" || formats[filepath.Join("Mix", "Other.m4a")] != "aac" {
		t.Fatalf("songs: %v", formats)
	}
}

// A failed song shows why on the dashboard.
func TestFailedSongShowsWhy(t *testing.T) {
	w := newWorld(t, nil, "")
	song(t, filepath.Join(w.music, hukumOpus), 1, 20, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 5, false)
	st, err := w.up.Upgrade("")
	if err != nil || st.Songs[0].Status != StatusFailed || !strings.Contains(st.Songs[0].Note, "no lossless copy") {
		t.Fatalf("a scheduled run carries on past a failed song: %v %+v", err, st.Songs[0])
	}
	if _, err := w.up.Upgrade(hukumOpus); err == nil || !strings.Contains(err.Error(), "no lossless copy") {
		t.Fatalf("upgrade now says why it failed: %v", err)
	}
	st, _ = w.up.Stats()
	if !strings.Contains(st.Songs[0].Note, "no lossless copy") {
		t.Fatalf("after a stats run: %+v", st.Songs[0])
	}
}

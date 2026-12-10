package musicbrainz

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"explo/src/models"
	"explo/src/util"
)

func credit(names ...string) []artistCredit {
	out := make([]artistCredit, len(names))
	for i, n := range names {
		out[i].Name, out[i].Artist.Name, out[i].Artist.ID = n, n, "id-"+n
	}
	return out
}

func rel(id, title, status string) release {
	r := release{ID: id, Title: title, Status: status}
	r.Media = append(r.Media, struct {
		Position   int `json:"position"`
		TrackCount int `json:"track-count"`
		Track      []struct {
			ID     string `json:"id"`
			Number string `json:"number"`
		} `json:"track"`
	}{Position: 1, TrackCount: 10})
	return r
}

func rec(id string, score, seconds int, title string, artists []string, rels ...release) recording {
	return recording{ID: id, Score: score, Title: title, Length: seconds * 1000, ArtistCredit: credit(artists...), Releases: rels}
}

// Each rule on its own: what passes and what just fails.
func TestChooseRules(t *testing.T) {
	q := Query{Title: "Rowdy Baby", Artists: []string{"Dhanush", "Dhee"}, Album: "Maari 2", DurationSec: 283}
	maari := rel("r-maari", "Maari 2", "Official")
	both := []string{"Dhanush", "Dhee"}
	cases := []struct {
		name   string
		q      Query
		recs   []recording
		want   string // recording ID, "" = none
		wantRl string // release ID
	}{
		{"score 80 is enough", q, []recording{rec("a", 80, 283, "Rowdy Baby", both, maari)}, "a", "r-maari"},
		{"score 79 is not", q, []recording{rec("a", 79, 283, "Rowdy Baby", both, maari)}, "", ""},
		{"3 s longer is the same cut", q, []recording{rec("a", 100, 286, "Rowdy Baby", both, maari)}, "a", "r-maari"},
		{"4 s longer is not", q, []recording{rec("a", 100, 287, "Rowdy Baby", both, maari)}, "", ""},
		{"no length: can't tell", q, []recording{rec("a", 100, 0, "Rowdy Baby", both, maari)}, "", ""},
		{"another title", q, []recording{rec("a", 100, 283, "Rowdy Baby (Reprise)", both, maari)}, "", ""},
		{"a dub by its title", q, []recording{rec("a", 100, 283, "Rowdy Baby - Telugu", both, maari)}, "", ""},
		{"a dub by every release", q, []recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-te", "Maari 2 (Telugu)", "Official"))}, "", ""},
		{"a dubbed release is passed over", q, []recording{rec("a", 100, 283, "Rowdy Baby", both,
			rel("r-te", "Maari 2 (Telugu)", "Official"), maari)}, "a", "r-maari"},
		{"no releases: the recording alone", q, []recording{rec("a", 100, 283, "Rowdy Baby", both)}, "a", ""},
		{"no artist credit", q, []recording{rec("a", 100, 283, "Rowdy Baby", nil, maari)}, "", ""},
		{"two of three singers credited", q, []recording{rec("a", 100, 283, "Rowdy Baby", []string{"Dhanush", "Dhee", "Yuvan Shankar Raja"}, maari)}, "a", "r-maari"},
		{"listed twice, no album to break a tie", Query{Title: "Rowdy Baby", Artists: both, DurationSec: 283},
			[]recording{rec("a", 100, 283, "Rowdy Baby", both, maari), rec("a", 100, 283, "Rowdy Baby", both, maari)}, "a", "r-maari"},
		// Ours says Tamil; MusicBrainz titles usually carry no language at all.
		{"a Tamil song, untagged on MusicBrainz", Query{Title: "Hukum", Artists: []string{"Anirudh Ravichander"}, Album: "Jailer (Tamil)", DurationSec: 207},
			[]recording{rec("a", 100, 207, "Hukum", []string{"Anirudh Ravichander"}, rel("r-j", "Jailer", "Official"))}, "a", "r-j"},
		{"first of two official releases", Query{Title: "Rowdy Baby", Artists: both, DurationSec: 283},
			[]recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-1", "Hits 1", "Official"), rel("r-2", "Hits 2", "Official"))}, "a", "r-1"},
		{"listed twice in the results", q, []recording{rec("a", 100, 283, "Rowdy Baby", both, maari), rec("a", 100, 283, "Rowdy Baby", both, maari)}, "a", "r-maari"},
		// The album only breaks ties: one fitting recording on another release still counts.
		{"one fit, on a compilation", q, []recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-hits", "Dhanush Hits", "Official"))}, "a", "r-hits"},
		{"two fit, one on the album", q, []recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-hits", "Dhanush Hits", "Official")),
			rec("b", 100, 283, "Rowdy Baby", both, maari)}, "b", "r-maari"},
		{"two fit, one without releases", q, []recording{rec("a", 100, 283, "Rowdy Baby", both), rec("b", 100, 283, "Rowdy Baby", both, maari)}, "b", "r-maari"},
		{"two fit, neither on the album", q, []recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-1", "Hits 1", "Official")),
			rec("b", 100, 283, "Rowdy Baby", both, rel("r-2", "Hits 2", "Official"))}, "", ""},
		{"official release before a promo", Query{Title: "Rowdy Baby", Artists: both, DurationSec: 283},
			[]recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-promo", "Promo", "Promotion"), rel("r-off", "Hits", "Official"))}, "a", "r-off"},
		{"the album before an earlier official release", q,
			[]recording{rec("a", 100, 283, "Rowdy Baby", both, rel("r-hits", "Hits", "Official"), maari)}, "a", "r-maari"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := choose(tc.q, tc.recs)
			switch {
			case tc.want == "" && m != nil:
				t.Fatalf("want none, got %s", m.RecordingID)
			case tc.want != "" && m == nil:
				t.Fatalf("want %s, got none", tc.want)
			case m != nil && (m.RecordingID != tc.want || m.ReleaseID != tc.wantRl):
				t.Fatalf("got %s on %s, want %s on %s", m.RecordingID, m.ReleaseID, tc.want, tc.wantRl)
			}
		})
	}
}

func TestCreditedAsAnotherName(t *testing.T) {
	c := credit("Anirudh")
	c[0].Artist.Name = "Anirudh Ravichander" // credited as "Anirudh", the artist is Anirudh Ravichander
	if !credited(c, artistSet([]string{"Anirudh Ravichander"})) || !credited(c, artistSet([]string{"Anirudh"})) {
		t.Fatal("either name is the artist")
	}
}

func TestToMatch(t *testing.T) {
	r := rec("rec", 100, 207, "Hukum", []string{"Anirudh Ravichander"})
	rl := rel("rel", "Jailer", "Official")
	rl.Date, rl.ReleaseGroup.ID = "2023", "rg"
	rl.Media[0].Track = append(rl.Media[0].Track, struct {
		ID     string `json:"id"`
		Number string `json:"number"`
	}{"trk", "5"})
	rl.Media = append(rl.Media, rl.Media[0])
	m := toMatch(r, &rl)
	want := Match{RecordingID: "rec", ArtistID: "id-Anirudh Ravichander", ReleaseID: "rel", ReleaseTrackID: "trk", ReleaseGroupID: "rg",
		AlbumArtistID: "id-Anirudh Ravichander", Album: "Jailer", AlbumArtist: "Anirudh Ravichander", TrackNumber: 5, TrackTotal: 10,
		DiscNumber: 1, DiscTotal: 2, Year: 2023}
	if *m != want {
		t.Fatalf("got %+v\nwant %+v", *m, want)
	}
	rl.ArtistCredit = credit("Various Artists") // the release's own credit wins over the recording's
	rl.Date = "202"
	rl.Media[0].Track[0].Number = "A1" // vinyl side: no number
	if m := toMatch(r, &rl); m.AlbumArtist != "Various Artists" || m.Year != 0 || m.TrackNumber != 0 {
		t.Fatalf("got %+v", *m)
	}
	rl.Media = nil
	if m := toMatch(r, &rl); m.DiscTotal != 0 || m.TrackNumber != 0 || m.ReleaseTrackID != "" {
		t.Fatalf("no media: %+v", *m)
	}
	if m := toMatch(rec("solo", 100, 1, "x", nil), nil); m.RecordingID != "solo" || m.ArtistID != "" || m.ReleaseID != "" {
		t.Fatalf("no release: %+v", *m)
	}
	if m := toMatch(rec("solo", 100, 1, "x", nil), &release{ID: "r"}); m.AlbumArtist != "" || m.ReleaseID != "r" {
		t.Fatalf("no credits anywhere: %+v", *m)
	}
}

func TestSameAlbum(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"Jailer", "Jailer (Original Motion Picture Soundtrack)", true},
		{"Master", "Master: Original Motion Picture Soundtrack", true},
		{"Vada", "Vada Chennai", true}, // 4 letters: contained counts
		{"Vada Chennai", "Vada", true},
		{"Leo", "Leo", true},
		{"Leo", "Leopard", false}, // under 4 letters: only the same name
		{"+", "+", true},
		{"+", "×", false},
		{"", "", false},
		{"Beast", "", false},
	} {
		if got := sameAlbum(tc.a, tc.b); got != tc.want {
			t.Errorf("sameAlbum(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestLookupNeedsTitleArtistAndLength(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL = srv.URL
	for _, q := range []Query{{"", []string{"A"}, "", 200}, {"T", nil, "", 200}, {"T", []string{"A"}, "", 0}} {
		if m, err := c.Lookup(q); m != nil || err != nil {
			t.Fatalf("%+v: %v %v", q, m, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("nothing to look up: MusicBrainz must not be asked")
	}
}

func TestLookupGivesUpWhenStillBusy(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL, c.wait, c.Retries = srv.URL, time.Millisecond, 2
	if _, err := c.Lookup(Query{"T", []string{"A"}, "", 200}); err == nil || calls.Load() != 3 {
		t.Fatalf("want an error after 1 + 2 retries, got %d calls, %v", calls.Load(), err)
	}
}

// MusicBrainz allows one request a second.
func TestLookupRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL = srv.URL
	start := time.Now()
	for i := 0; i < 2; i++ {
		if _, err := c.Lookup(Query{"T", []string{"A"}, "", 200}); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) < time.Second {
		t.Fatalf("two lookups in %s", time.Since(start))
	}
}

func TestApply(t *testing.T) {
	tr := models.Track{Album: "Jailer (OST)", AlbumArtist: "Anirudh", OriginalYear: 2023}
	(&Match{RecordingID: "rec", ReleaseID: "rel", TrackNumber: 5, DiscNumber: 1}).Apply(&tr)
	if tr.MusicBrainzTrackID != "rec" || tr.MusicBrainzAlbumID != "rel" || tr.TrackNumber != 5 || tr.DiscNumber != 1 ||
		tr.Album != "Jailer (OST)" || tr.AlbumArtist != "Anirudh" || tr.OriginalYear != 2023 {
		t.Fatalf("an empty match field must not clear the track's: %+v", tr)
	}
	(&Match{Album: "Jailer", AlbumArtist: "Anirudh Ravichander", Year: 2024}).Apply(&tr)
	if tr.Album != "Jailer" || tr.AlbumArtist != "Anirudh Ravichander" || tr.OriginalYear != 2024 {
		t.Fatalf("got %+v", tr)
	}
}

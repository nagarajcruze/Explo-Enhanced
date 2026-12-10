package musicbrainz

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"explo/src/util"
)

// serve answers every search with a recorded musicbrainz.org response (testdata/*.json).
func serve(t *testing.T, fixture string) *Client {
	t.Helper()
	body, err := os.ReadFile("testdata/" + fixture + ".json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL, c.wait = srv.URL, time.Millisecond
	return c
}

func TestLookup(t *testing.T) {
	cases := []struct {
		name, fixture string
		q             Query
		wantID        string // "" = no match
		wantAlbum     string
		wantTrack     int
	}{
		{"Tamil original, on its film album", "hukum",
			Query{"Hukum - Thalaivar Alappara", []string{"Anirudh Ravichander, Super Subu"}, "Jailer", 207},
			"43200bd5-ae7b-48a5-815d-ffca37d6c466", "Jailer", 5},
		// Only the Telugu dub is titled plain "Hukum": same composer, same album name, same length.
		{"Telugu dub is not the Tamil song", "hukum",
			Query{"Hukum", []string{"Anirudh Ravichander"}, "Jailer", 207}, "", "", 0},
		{"length differs: another cut", "hukum",
			Query{"Hukum - Thalaivar Alappara", []string{"Anirudh Ravichander"}, "Jailer", 190}, "", "", 0},
		{"artist differs", "hukum",
			Query{"Hukum - Thalaivar Alappara", []string{"Sid Sriram"}, "Jailer", 207}, "", "", 0},
		{"both singers known", "vaathi",
			Query{"Vaathi Coming", []string{"Anirudh Ravichander & Gana Balachandar"}, "Master", 228},
			"5dc3c29f-eba3-438c-b2ae-1f745d8d78b4", "Master: Original Motion Picture Soundtrack", 0},
		// One of two credited singers is what a dub looks like too, so it is not enough.
		{"one of two singers is not proof", "vaathi",
			Query{"Vaathi Coming", []string{"Anirudh Ravichander"}, "Master", 228}, "", "", 0},
		// Two studio recordings of one song on "+": take the one on most releases.
		{"duplicate recordings on the album", "lego",
			Query{"Lego House", []string{"Ed Sheeran"}, "+", 185}, "28e418ee", "+", 0},
		{"duplicates and no album: undecided", "lego",
			Query{"Lego House", []string{"Ed Sheeran"}, "", 185}, "", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := serve(t, tc.fixture).Lookup(tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantID == "" {
				if m != nil {
					t.Fatalf("want no match, got %s on %q", m.RecordingID, m.Album)
				}
				return
			}
			if m == nil {
				t.Fatalf("want %s, got no match", tc.wantID)
			}
			if !strings.HasPrefix(m.RecordingID, tc.wantID) || m.Album != tc.wantAlbum {
				t.Fatalf("got %s on %q, want %s on %q", m.RecordingID, m.Album, tc.wantID, tc.wantAlbum)
			}
			if tc.wantTrack != 0 && m.TrackNumber != tc.wantTrack {
				t.Fatalf("track %d, want %d", m.TrackNumber, tc.wantTrack)
			}
		})
	}
}

func TestLookupRetriesWhenBusy(t *testing.T) {
	body, _ := os.ReadFile("testdata/vaathi.json")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			http.Error(w, `{"error":"busy"}`, http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL, c.wait = srv.URL, time.Millisecond

	m, err := c.Lookup(Query{"Vaathi Coming", []string{"Anirudh Ravichander", "Gana Balachandar"}, "Master", 228})
	if err != nil || m == nil {
		t.Fatalf("want a match after two busy replies, got %v, %v", m, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("%d calls, want 3", calls.Load())
	}
}

func TestLookupGivesUpOnOtherErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad", http.StatusBadRequest)
	}))
	defer srv.Close()
	c := New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	c.BaseURL, c.wait = srv.URL, time.Millisecond

	if _, err := c.Lookup(Query{"Vaathi Coming", []string{"Anirudh Ravichander"}, "", 228}); err == nil || calls.Load() != 1 {
		t.Fatalf("want one call and an error, got %d calls, err %v", calls.Load(), err)
	}
}

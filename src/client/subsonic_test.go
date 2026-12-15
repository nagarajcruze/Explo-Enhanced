package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"explo/src/config"
	"explo/src/models"
	"explo/src/util"
)

// fakeNavidrome answers search3 like Navidrome: every query word must be in the song.
func fakeNavidrome(t *testing.T, library map[string][]map[string]any) *Subsonic {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		songs := library[r.URL.Query().Get("query")]
		resp := map[string]any{"subsonic-response": map[string]any{"status": "ok", "searchResult3": map[string]any{"song": songs}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return NewSubsonic(config.ClientConfig{URL: srv.URL}, util.NewHttp(util.HttpClientConfig{Timeout: 5}))
}

func TestSearchSongsShorterName(t *testing.T) {
	kovai := map[string]any{"id": "lib-kovai", "title": "Kovai Gethu", "artist": "Hiphop Tamizha", "album": "Kovai Gethu", "duration": 178}
	c := fakeNavidrome(t, map[string][]map[string]any{"Kovai Gethu": {kovai}})

	kept := &models.Track{CleanTitle: "Kovai Gethu Anthem", Title: "Kovai Gethu Anthem",
		VideoTitle: "Kovai Gethu Anthem | The Times Of India | Hiphop Tamizha", VideoDuration: 199000}
	official := &models.Track{CleanTitle: "Kovai Gethu Anthem", Title: "Kovai Gethu Anthem", MainArtist: "Hiphop Tamizha"}
	if err := c.SearchSongs([]*models.Track{kept, official}); err != nil {
		t.Fatal(err)
	}
	if !kept.Present || kept.ID != "lib-kovai" {
		t.Error("a kept video should find the library song under its shorter name")
	}
	if official.Present {
		t.Error("only kept videos are shortened: an official song's title is already exact")
	}

	// a kept video with the same title as another artist's song in the library: not "already have it"
	other := map[string]any{"id": "lib-other", "title": "Pattampoochi", "artist": "Malgudi Shuba", "album": "Yenna Paaru", "duration": 290, "path": "x/y.flac"}
	c = fakeNavidrome(t, map[string][]map[string]any{"Pattampoochi": {other}})
	pattam := &models.Track{CleanTitle: "Pattampoochi", Title: "Pattampoochi", Artist: "Some Channel", MainArtist: "Some Channel",
		VideoTitle: "Pattampoochi (feat. Suriya & Mamitha Baiju)", VideoDuration: 230000}
	if err := c.SearchSongs([]*models.Track{pattam}); err != nil {
		t.Fatal(err)
	}
	if pattam.Present {
		t.Error("same title but no proof it's the same song: must be downloaded")
	}
}

// Navidrome can't find "Andangakka" when asked for "Andangkaka": the first letters of the name find it.
func TestSearchSongsSpelling(t *testing.T) {
	andang := map[string]any{"id": "lib-andang", "title": "Andangakka", "artist": "Harris Jayaraj, Jassie Gift", "album": "Anniyan", "duration": 337, "path": "a/b.flac"}
	c := fakeNavidrome(t, map[string][]map[string]any{"Anda": {andang}})
	kept := &models.Track{CleanTitle: "Andangkaka Kondakari", Title: "Andangkaka Kondakari", Artist: "Some Channel",
		VideoTitle: "Andangkaka Kondakari - 4K Video Song | Anniyan | Vikram | Harris Jayaraj", VideoDuration: 339000}
	if err := c.SearchSongs([]*models.Track{kept}); err != nil {
		t.Fatal(err)
	}
	if !kept.Present || kept.ID != "lib-andang" {
		t.Error("a differently spelled library song should be found through the name's first letters")
	}
}

// Real case ("My Replay Mix"): a kept slowed + reverb video. After download it must find its own file,
// or it's left out of the playlist and downloaded again every run; the official song must not.
func TestSearchSongsFanEdit(t *testing.T) {
	own := map[string]any{"id": "lib-slowed", "title": "Thuli Thuli (Slowed Reverb)", "artist": "Tanvi Shah, Haricharan", "duration": 270, "path": "a/b.opus"}
	c := fakeNavidrome(t, map[string][]map[string]any{"Thuli Thuli (Slowed Reverb)": {own}, "Thuli Thuli": {own}})
	kept := &models.Track{CleanTitle: "Thuli Thuli (Slowed Reverb)", Title: "Thuli Thuli (Slowed Reverb)", Artist: "Tanvi Shah, Haricharan",
		MainArtist: "Tanvi Shah", VideoTitle: "Thuli Thuli (Slowed Reverb)", VideoDuration: 270000, NameIsSong: true}
	official := &models.Track{CleanTitle: "Thuli Thuli", Title: "Thuli Thuli", MainArtist: "Tanvi Shah", Album: "Paiya", Duration: 270000}
	if err := c.SearchSongs([]*models.Track{kept, official}); err != nil {
		t.Fatal(err)
	}
	if !kept.Present || kept.ID != "lib-slowed" {
		t.Error("the downloaded fan edit should be found for the playlist")
	}
	if official.Present {
		t.Error("the official song is not the fan edit: it must be downloaded")
	}
}

// A playlist Navidrome already has is updated in place, so its ID (and links and app pins to it)
// survives a run; only a new name makes a new playlist.
func TestCreatePlaylistUpdatesTheOldOne(t *testing.T) {
	var created url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "createPlaylist") {
			created = r.URL.Query()
		}
		_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","playlists":{"playlist":[{"id":"old","name":"New Music Tamil"}]},"playlist":{"id":"x"}}}`))
	}))
	t.Cleanup(srv.Close)
	songs := []*models.Track{{ID: "s1", Present: true}, {ID: "s2", Present: true}}
	for name, wantID := range map[string]string{"New Music Tamil": "old", "Top Weekly": ""} {
		c := NewSubsonic(config.ClientConfig{URL: srv.URL, PlaylistName: name}, util.NewHttp(util.HttpClientConfig{Timeout: 5}))
		if err := c.CreatePlaylist(songs); err != nil {
			t.Fatal(err)
		}
		if created.Get("playlistId") != wantID || len(created["songId"]) != 2 {
			t.Errorf("%s: playlistId %q (want %q), songs %v", name, created.Get("playlistId"), wantID, created["songId"])
		}
	}
}

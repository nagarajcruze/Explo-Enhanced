package downloader

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"explo/src/config"
	"explo/src/models"
	"explo/src/musicbrainz"
	"explo/src/util"
)

// The real Tamil "Hukum" recording on Jailer, as musicbrainz.org returns it (trimmed).
const hukumMB = `{"recordings":[{"id":"43200bd5-ae7b-48a5-815d-ffca37d6c466","score":100,"title":"Hukum – Thalaivar Alappara","length":207000,
"artist-credit":[{"name":"Anirudh Ravichander","artist":{"id":"cf76861a-c1f5-456d-8d17-5994d05eecf8","name":"Anirudh Ravichander"}}],
"releases":[{"id":"275532ec-0908-4caa-9448-1cffd293af56","title":"Jailer","status":"Official","date":"2023-07-23",
"artist-credit":[{"name":"Anirudh Ravichander","artist":{"id":"cf76861a-c1f5-456d-8d17-5994d05eecf8","name":"Anirudh Ravichander"}}],
"release-group":{"id":"daeab9a1-87dc-4839-be7a-e9df7510da36","primary-type":"Album"},
"media":[{"position":1,"track-count":8,"track":[{"id":"33c0d5c9-318d-4deb-835f-16e977b66627","number":"5"}]}]}]}]}`

// fakeMB serves hukumMB and counts the lookups.
func fakeMB(t *testing.T) (*musicbrainz.Client, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(hukumMB))
	}))
	t.Cleanup(srv.Close)
	mb := musicbrainz.New(util.NewHttp(util.HttpClientConfig{Timeout: 5}))
	mb.BaseURL = srv.URL
	return mb, &calls
}

// soulseekFile writes a 207 s silent FLAC with the given tags into <dir>/<user dir>/<name>.
func soulseekFile(t *testing.T, dir, name string, tags ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if err := os.MkdirAll(filepath.Join(dir, "Jailer (2023)"), 0755); err != nil {
		t.Fatal(err)
	}
	args := []string{"-v", "error", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "207"}
	for _, tag := range tags {
		args = append(args, "-metadata", tag)
	}
	if out, err := exec.Command("ffmpeg", append(args, filepath.Join(dir, "Jailer (2023)", name))...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

func hukumTrack() *models.Track {
	return &models.Track{Title: "Hukum - Thalaivar Alappara", CleanTitle: "Hukum - Thalaivar Alappara",
		Artist: "Anirudh Ravichander, Super Subu", MainArtist: "Anirudh Ravichander", Album: "Jailer",
		File: "05 - Hukum.flac"}
}

func TestSoulseekDownloadGetsMBID(t *testing.T) {
	cases := []struct {
		name      string
		overwrite bool
		rename    bool
	}{
		{"file's own tags kept", false, false},
		{"tags overwritten", true, false},
		{"renamed file", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			from, to := t.TempDir(), t.TempDir()
			soulseekFile(t, from, "05 - Hukum.flac", "title=Hukum (Uploader Title)", "album=Jailer")
			mb, calls := fakeMB(t)
			c := &Slskd{Cfg: config.Slskd{OverwriteMetadata: tc.overwrite, RenameTrack: tc.rename}, MB: mb}
			track := hukumTrack()

			if err := c.MoveDownload(from, to, "Jailer (2023)", track); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("%d MusicBrainz lookups, want 1", calls.Load())
			}
			tags := probeTags(t, filepath.Join(to, track.File))
			if tags["musicbrainz_trackid"] != "43200bd5-ae7b-48a5-815d-ffca37d6c466" ||
				tags["musicbrainz_albumid"] != "275532ec-0908-4caa-9448-1cffd293af56" {
				t.Fatalf("MusicBrainz IDs not written: %v", tags)
			}
			wantTitle := "Hukum (Uploader Title)" // tags not overwritten: the file's own title stays
			if tc.overwrite {
				wantTitle = "Hukum - Thalaivar Alappara"
			}
			if tags["title"] != wantTitle {
				t.Fatalf("title %q, want %q", tags["title"], wantTitle)
			}
		})
	}
}

func TestSoulseekDownloadKeepsItsOwnMBID(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	soulseekFile(t, from, "05 - Hukum.flac", "MUSICBRAINZ_TRACKID=11111111-1111-1111-1111-111111111111")
	mb, calls := fakeMB(t)
	c := &Slskd{MB: mb}
	track := hukumTrack()

	if err := c.MoveDownload(from, to, "Jailer (2023)", track); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("a file tagged by its uploader needs no lookup")
	}
	if got := probeTags(t, filepath.Join(to, track.File))["musicbrainz_trackid"]; got != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("file's own ID replaced: %q", got)
	}
}

func TestSoulseekDownloadNoConfidentMatch(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	soulseekFile(t, from, "05 - Hukum.flac", "title=Hukum")
	mb, _ := fakeMB(t)
	c := &Slskd{MB: mb}
	track := hukumTrack()
	track.MainArtist, track.Artist = "Sid Sriram", "Sid Sriram" // not the artist MusicBrainz credits

	if err := c.MoveDownload(from, to, "Jailer (2023)", track); err != nil {
		t.Fatal(err)
	}
	tags := probeTags(t, filepath.Join(to, track.File))
	if tags["musicbrainz_trackid"] != "" || tags["title"] != "Hukum" {
		t.Fatalf("file must stay as downloaded, got %v", tags)
	}
}

func probeTags(t *testing.T, path string) map[string]string {
	t.Helper()
	p, err := util.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for k, v := range p.Tags {
		tags[strings.ToLower(k)] = v
	}
	return tags
}

// ListenBrainz tracks arrive with an ID; it goes into the file only when the file is that length.
func TestSoulseekDownloadDiscoveryMBID(t *testing.T) {
	for _, tc := range []struct {
		name       string
		durationMs int
		want       string
	}{
		{"same length", 207000, "22222222-2222-2222-2222-222222222222"},
		{"another cut", 150000, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := t.TempDir(), t.TempDir()
			soulseekFile(t, from, "05 - Hukum.flac")
			mb, calls := fakeMB(t)
			c := &Slskd{MB: mb}
			track := hukumTrack()
			track.MusicBrainzTrackID, track.Duration = "22222222-2222-2222-2222-222222222222", tc.durationMs

			if err := c.MoveDownload(from, to, "Jailer (2023)", track); err != nil {
				t.Fatal(err)
			}
			if got := probeTags(t, filepath.Join(to, track.File))["musicbrainz_trackid"]; got != tc.want || calls.Load() != 0 {
				t.Fatalf("got %q after %d lookups, want %q and none", got, calls.Load(), tc.want)
			}
		})
	}
}

func TestLibraryPath(t *testing.T) {
	for _, tc := range []struct {
		track models.Track
		want  string
	}{
		{models.Track{AlbumArtist: "Anirudh Ravichander", Album: "Jailer", TrackNumber: 5, CleanTitle: "Hukum - Thalaivar Alappara", File: "x.flac"},
			"Anirudh Ravichander/Jailer/05 - Hukum - Thalaivar Alappara.flac"},
		{models.Track{AlbumArtist: "Anirudh Ravichander", Album: "Master: Original Motion Picture Soundtrack", TrackNumber: 1, CleanTitle: "Vaathi Coming", File: "x.flac"},
			"Anirudh Ravichander/Master - Original Motion Picture Soundtrack/01 - Vaathi Coming.flac"},
		{models.Track{AlbumArtist: "AC/DC", Album: "Back in Black", CleanTitle: "Shoot to Thrill", File: "x.flac"},
			"AC-DC/Back in Black/Shoot to Thrill.flac"}, // no track number: no "00 - "
	} {
		if got, err := LibraryPath(tc.track); err != nil || got != tc.want {
			t.Errorf("got %q %v, want %q", got, err, tc.want)
		}
	}
}

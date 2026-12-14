package downloader

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"explo/src/config"
	"explo/src/models"

	"github.com/wader/goutubedl"
)

// A song YouTube refuses gives one log line, written by the download loop from the returned
// error, with the song, its video and the reason. The downloader itself logs nothing.
func TestFailedYouTubeDownloadIsOneLine(t *testing.T) {
	ytdlp := filepath.Join(t.TempDir(), "yt-dlp")
	script := "#!/bin/sh\necho 'ERROR: [youtube] MIHwln-gH5A: unable to download video data: HTTP Error 403: Forbidden' >&2\nexit 1\n"
	if err := os.WriteFile(ytdlp, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	oldPath, oldLog := goutubedl.Path, slog.Default()
	t.Cleanup(func() { goutubedl.Path = oldPath; slog.SetDefault(oldLog) })
	goutubedl.Path = ytdlp
	var logged bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))

	c := &Youtube{DownloadDir: t.TempDir(), Cfg: config.Youtube{FileExtension: "opus"}}
	track := &models.Track{Title: "Love Birds", Artist: "Hiphop Tamizha, Shashaa Tirupati", ID: "MIHwln-gH5A"}
	err := c.GetTrack(track)
	if err == nil || track.Present {
		t.Fatal("the download must fail")
	}
	for _, want := range []string{"Love Birds", "Hiphop Tamizha, Shashaa Tirupati", "MIHwln-gH5A", "HTTP Error 403: Forbidden"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must say %q: %s", want, err)
		}
	}
	if logged.Len() != 0 {
		t.Fatalf("the downloader logged the failure itself:\n%s", logged.String())
	}
}

package downloader

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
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
	oldPath, oldWait, oldLog := goutubedl.Path, refusedWait, slog.Default()
	t.Cleanup(func() { goutubedl.Path, refusedWait = oldPath, oldWait; slog.SetDefault(oldLog) })
	goutubedl.Path, refusedWait = ytdlp, 0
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

// fakeYtdlp refuses the first `refusals` downloads with a 403, as YouTube does in bad spells, then
// serves a real Opus stream. It returns the file that gets one line per download tried.
func fakeYtdlp(t *testing.T, refusals int) (tried string) {
	t.Helper()
	dir := t.TempDir()
	audio, tried := filepath.Join(dir, "a.opus"), filepath.Join(dir, "tried")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=d=1", "-c:a", "libopus", audio).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
*--dump-single-json*)
	echo '{"id":"MIHwln-gH5A","title":"Love Birds","formats":[{"format_id":"251","acodec":"opus","vcodec":"none"}]}'
	exit 0 ;;
esac
echo try >> '%[1]s'
if [ $(wc -l < '%[1]s') -le %[2]d ]; then
	echo 'ERROR: unable to download video data: HTTP Error 403: Forbidden' >&2
	exit 1
fi
echo '[download] Destination: -' >&2
cat '%[3]s'
`, tried, refusals, audio)
	path := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	oldPath, oldWait := goutubedl.Path, refusedWait
	t.Cleanup(func() { goutubedl.Path, refusedWait = oldPath, oldWait })
	goutubedl.Path, refusedWait = path, 0
	return tried
}

// YouTube refuses a good video now and then; asking again gets it, so the song is not left missing.
func TestRefusedYouTubeDownloadIsTriedAgain(t *testing.T) {
	for _, c := range []struct {
		refusals, tries int
		saved           bool
	}{
		{0, 1, true},
		{2, 3, true},
		{9, 3, false}, // refused every time: give up
	} {
		tried := fakeYtdlp(t, c.refusals)
		y := &Youtube{DownloadDir: t.TempDir(), Cfg: config.Youtube{FileExtension: "opus"}}
		track := &models.Track{Title: "Love Birds", Artist: "Hiphop Tamizha", ID: "MIHwln-gH5A"}
		err := y.GetTrack(track)
		if (err == nil) != c.saved || track.Present != c.saved {
			t.Errorf("%d refusals: err %v, present %v, want saved %v", c.refusals, err, track.Present, c.saved)
		}
		if _, statErr := os.Stat(filepath.Join(y.DownloadDir, track.File)); (statErr == nil) != c.saved {
			t.Errorf("%d refusals: file on disk: %v, want saved %v", c.refusals, statErr, c.saved)
		}
		log, _ := os.ReadFile(tried)
		if n := strings.Count(string(log), "try"); n != c.tries {
			t.Errorf("%d refusals: tried %d times, want %d", c.refusals, n, c.tries)
		}
	}
}

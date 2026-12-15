package util

import (
	"bytes"
	"log"
	"os/exec"
	"path/filepath"
	"testing"

	ffmpeg "github.com/u2takey/ffmpeg-go"
)

// Saving a song writes no "compiled command: ffmpeg …" line to the log.
func TestWriteMetadataLogsNoCommand(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "a.opus"), filepath.Join(t.TempDir(), "b.opus")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=d=1", "-c:a", "libopus", src).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	var logged bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(old) })

	opts := ffmpeg.KwArgs{"c": "copy", "metadata": []string{"title=Love Birds"}, "loglevel": "error"}
	if err := WriteMetadata([]*ffmpeg.Stream{ffmpeg.Input(src)}, "", dst, opts); err != nil {
		t.Fatal(err)
	}
	if saved, err := Probe(dst); err != nil || saved.Tags["title"] != "Love Birds" {
		t.Fatalf("the song was not saved: %+v %v", saved, err)
	}
	if logged.Len() != 0 {
		t.Fatalf("logged: %s", logged.String())
	}
}

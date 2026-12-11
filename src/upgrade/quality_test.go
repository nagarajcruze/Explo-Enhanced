package upgrade

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lossyCopy writes a FLAC of src that went through a lossy codec first (ffmpeg codec args).
func lossyCopy(t *testing.T, src, dst, ext string, codec ...string) {
	t.Helper()
	mid := filepath.Join(t.TempDir(), "mid."+ext)
	for _, args := range [][]string{append(append([]string{"-i", src}, codec...), mid), {"-i", mid, "-ar", "44100", "-sample_fmt", "s16", dst}} {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
}

func TestUpgradeRefusesFLACMadeFromLossy(t *testing.T) {
	for name, codec := range map[string][]string{
		"mp3": {"-c:a", "libmp3lame", "-b:a", "128k"},
		"m4a": {"-c:a", "aac", "-b:a", "128k"},
	} {
		t.Run(name, func(t *testing.T) {
			real := filepath.Join(t.TempDir(), "real.flac")
			song(t, real, 1, 207)
			fake := filepath.Join(t.TempDir(), "fake.flac")
			lossyCopy(t, real, fake, name, codec...)
			w := newWorld(t, map[string]string{hukumFLAC: fake}, "hukum")
			song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
			w.library(t)
			w.play(t, hukumOpus, 5, false)

			st, _ := w.up.Upgrade("")
			if f := st.Failures[hukumOpus]; !strings.Contains(f.Reason, "made from a lossy file") {
				t.Fatalf("failure reason: %q", f.Reason)
			}
			if !exists(filepath.Join(w.music, hukumOpus)) || exists(w.up.Cfg.Dir) {
				t.Fatal("nothing may change")
			}
			if entries, _ := os.ReadDir(w.slskd); len(entries) != 0 {
				t.Fatal("the refused download should be deleted")
			}
		})
	}
}

func TestUpgradeRefusesBelowCDQuality(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src.flac")
	song(t, src, 1, 207)
	low := filepath.Join(t.TempDir(), "low.flac")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", src, "-ar", "32000", "-sample_fmt", "s16", low).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	w := newWorld(t, map[string]string{hukumFLAC: low}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 5, false)

	st, _ := w.up.Upgrade("")
	if f := st.Failures[hukumOpus]; !strings.Contains(f.Reason, "16-bit/32.0 kHz, below CD quality") {
		t.Fatalf("failure reason: %q", f.Reason)
	}
}

func TestUpgradeTriesTheNextFLAC(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real.flac")
	song(t, real, 1, 207)
	fake := filepath.Join(t.TempDir(), "fake.flac")
	lossyCopy(t, real, fake, "mp3", "-c:a", "libmp3lame", "-b:a", "128k")
	fakeName := `@@a\Anirudh Ravichander\Jailer\Hukum - Thalaivar Alappara.flac` // offered first
	w := newWorld(t, map[string]string{fakeName: fake, hukumFLAC: real}, "hukum")
	song(t, filepath.Join(w.music, hukumOpus), 1, 207, hukumTags...)
	w.library(t)
	w.play(t, hukumOpus, 5, false)

	st, err := w.up.Upgrade("")
	if err != nil || len(st.History) != 1 {
		t.Fatalf("the real FLAC should be used after the fake one: %v %+v", err, st.Failures)
	}
	spec, err := spectrum(filepath.Join(w.up.Cfg.Dir, st.History[0].To))
	if _, drop := cliff(spec); err != nil || drop >= 20 {
		t.Fatalf("the placed FLAC is the fake one (drop %.0f dB, %v)", drop, err)
	}
	if entries, _ := os.ReadDir(w.slskd); len(entries) != 0 {
		t.Fatal("both downloads should be cleaned up")
	}
}

func TestCliff(t *testing.T) {
	flat := func(level float64, untilHz float64) []float64 {
		b := make([]float64, int(topHz/bandHz))
		for i := range b {
			if b[i] = level; float64(i)*bandHz >= untilHz {
				b[i] = -90
			}
		}
		return b
	}
	for _, c := range []struct {
		name    string
		bands   []float64
		hz      float64
		refused bool
	}{
		{"MP3 128k stops at 16.5 kHz", flat(-20, 16500), 16500, true},
		{"Opus stops at 20 kHz", flat(-20, 20000), 20000, true},
		{"a CD from a 48 kHz master stops at 21.5 kHz", flat(-20, 21500), 0, false},
		{"real sound reaches 22 kHz", flat(-20, topHz), 0, false},
		{"tape hiss: quiet but no cliff", flat(-70, topHz), 0, false},
	} {
		hz, drop := cliff(c.bands)
		if (drop >= maxCliffDB) != c.refused || (c.refused && hz != c.hz) {
			t.Errorf("%s: cliff at %.0f Hz, drop %.0f dB", c.name, hz, drop)
		}
	}
}

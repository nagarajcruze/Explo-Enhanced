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
	_ = os.MkdirAll(filepath.Dir(dst), 0755)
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

func TestCheckQuality(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	lib, data := t.TempDir(), t.TempDir()
	real := filepath.Join(lib, "Anirudh Ravichander", "Jailer", "05 - Hukum.flac")
	song(t, real, 1, 30)
	fake := filepath.Join(lib, "Anirudh Ravichander", "Leo", "02 - Badass.flac") // two folders down
	lossyCopy(t, real, fake, "mp3", "-c:a", "libmp3lame", "-b:a", "128k")
	low := filepath.Join(lib, "Old", "low.flac")
	_ = os.MkdirAll(filepath.Dir(low), 0755)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", real, "-ar", "22050", "-sample_fmt", "s16", low).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	broken := filepath.Join(lib, "Old", "broken.flac")
	_ = os.WriteFile(broken, []byte("not audio"), 0644)
	_ = copyFile(fake, filepath.Join(lib, ".explo-trash", "old.flac")) // hidden folders are skipped
	song(t, filepath.Join(lib, "Old", "song.opus"), 1, 30)             // only FLACs are checked

	rep, err := CheckQuality(lib+"/", data)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{real: QualityReal, fake: QualityLossy, low: QualityLowRes, broken: QualityUnreadable}
	if len(rep.Files) != len(want) {
		t.Fatalf("checked %d files, want %d: %v", len(rep.Files), len(want), rep.Files)
	}
	for path, verdict := range want {
		if q := rep.Files[path]; q.Verdict != verdict {
			t.Errorf("%s: %s (%s), want %s", path, q.Verdict, q.Note, verdict)
		}
	}
	if q := rep.Files[fake]; !strings.Contains(q.Note, "made from a lossy file") || q.CutKHz < 15 || q.CutKHz > 18 {
		t.Errorf("fake: %+v", q)
	}

	// A second run reuses unchanged files, checks changed ones and forgets deleted ones.
	saved, _ := LoadQuality(data)
	q := saved.Files[real]
	q.Note = "from the first run"
	saved.Files[real] = q
	if err := saved.save(data); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(low); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(real, broken); err != nil {
		t.Fatal(err)
	}
	rep, err = CheckQuality(lib, data)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files[real].Note != "from the first run" || rep.Files[broken].Verdict != QualityReal {
		t.Errorf("unchanged file must not be checked again, changed one must: %+v %+v", rep.Files[real], rep.Files[broken])
	}
	if _, ok := rep.Files[low]; ok || len(rep.Files) != 3 {
		t.Errorf("deleted file still listed: %v", rep.Files)
	}
	// Checking one artist leaves the rest of the report alone.
	if rep, err = CheckQuality(filepath.Join(lib, "Anirudh Ravichander", "Leo"), data); err != nil || len(rep.Files) != 3 {
		t.Fatalf("%v %v", err, rep.Files)
	}
	if _, err := CheckQuality(filepath.Join(lib, "missing"), data); err == nil {
		t.Error("a missing folder must be an error")
	}
}

package upgrade

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"math/cmplx"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"explo/src/util"
)

const (
	fftSize  = 4096
	bandHz   = 250.0
	topHz    = 22000.0 // CD audio reaches 22.05 kHz
	analyzeS = 120     // seconds analysed, like the fingerprint
)

// spectrum is a song's average loudness (dB) per 250 Hz band from 0 to 22 kHz.
func spectrum(path string) ([]float64, error) {
	rate := 44100
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=sample_rate",
		"-of", "csv=p=0", path).Output()
	if err == nil {
		if r, err := strconv.Atoi(string(bytes.TrimSpace(out))); err == nil && r > 0 {
			rate = r
		}
	}
	pcm, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-t", strconv.Itoa(analyzeS), "-ac", "1", "-f", "f32le", "-").Output()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg %s: %w", path, err)
	}
	samples := make([]float32, len(pcm)/4)
	if err := binary.Read(bytes.NewReader(pcm[:len(samples)*4]), binary.LittleEndian, samples); err != nil {
		return nil, err
	}
	return bands(powerSpectrum(samples), rate), nil
}

// powerSpectrum averages the Hann-windowed power of each frequency bin over the song.
func powerSpectrum(samples []float32) []float64 {
	power := make([]float64, fftSize/2)
	frame := make([]complex128, fftSize)
	n := 0
	for start := 0; start+fftSize <= len(samples); start += fftSize {
		for i := range frame {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/fftSize)
			frame[i] = complex(float64(samples[start+i])*w, 0)
		}
		fft(frame)
		for i := range power {
			power[i] += real(frame[i])*real(frame[i]) + imag(frame[i])*imag(frame[i])
		}
		n++
	}
	for i := range power {
		power[i] /= float64(max(n, 1))
	}
	return power
}

// bands turns bin powers into dB per 250 Hz band up to 22 kHz (fewer when the rate is lower).
func bands(power []float64, rate int) []float64 {
	binHz := float64(rate) / fftSize
	var out []float64
	for lo := 0.0; lo+bandHz <= min(topHz, float64(rate)/2); lo += bandHz {
		sum, k := 0.0, 0
		for i := int(lo / binHz); i < len(power) && float64(i)*binHz < lo+bandHz; i++ {
			sum += power[i]
			k++
		}
		out = append(out, 10*math.Log10(sum/float64(max(k, 1))+1e-30))
	}
	return out
}

// fft is an in-place radix-2 Cooley-Tukey transform; len(a) must be a power of two.
func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		step := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := 0; k < size/2; k++ {
				u, v := a[start+k], a[start+k+size/2]*w
				a[start+k], a[start+k+size/2] = u+v, u-v
				w *= step
			}
		}
	}
}

// cliff finds the sharpest drop in the top of the spectrum, and where the silence above it starts. Lossy encoders cut everything above a frequency
// (MP3 128k ~16.5 kHz, AAC ~17.5, Opus and MP3 320k ~20); real recordings fade out gradually.
func cliff(b []float64) (hz, drop float64) {
	for i := int(cliffFromHz / bandHz); i+2 <= len(b) && float64(i)*bandHz <= cliffToHz; i++ {
		below := max(b[i-1], b[i-2])
		above := b[i+1] // b[i] may hold the encoder's roll-off
		for _, v := range b[i+1 : min(len(b), i+7)] {
			above = max(above, v)
		}
		if d := below - above; d > drop {
			hz, drop = float64(i+1)*bandHz, d
		}
	}
	return hz, drop
}

const (
	// maxCliffDB: real recordings measured drop at most 16 dB; FLACs made from MP3 (128/320k),
	// AAC or Opus 24 to 61 dB. High-quality VBR MP3 (V0) and Vorbis copies keep their top and pass.
	maxCliffDB  = 20.0
	cliffFromHz = 12000.0
	cliffToHz   = 21000.0 // real CDs made from 48 kHz masters may stop at 21.5-22 kHz
)

// Verdicts of the quality check.
const (
	QualityReal       = "real"       // 16-bit/44.1 kHz or better, and sound up to the top
	QualityLossy      = "lossy"      // made from an MP3, AAC or Opus: the sound stops at a cliff
	QualityLowRes     = "below-cd"   // under 16-bit or 44.1 kHz
	QualityUnreadable = "unreadable" // ffmpeg can't read it, or it isn't FLAC inside
)

// Quality is one FLAC's check.
type Quality struct {
	Path       string    `json:"path"` // as Explo sees it
	Size       int64     `json:"size"`
	Modified   time.Time `json:"modified"`
	SampleRate int       `json:"sampleRate"`
	BitDepth   int       `json:"bitDepth"`
	CutKHz     float64   `json:"cutKHz"` // where the sharpest drop ends
	DropDB     float64   `json:"dropDB"`
	Verdict    string    `json:"verdict"`
	Note       string    `json:"note,omitempty"`
}

// judge checks one FLAC: real CD quality, or why not (in Note).
func judge(path string) Quality {
	q := Quality{Path: path}
	p, err := util.Probe(path)
	switch {
	case err != nil:
		q.Verdict, q.Note = QualityUnreadable, err.Error()
		return q
	case p.Codec != "flac" || p.SampleRate == 0:
		q.Verdict, q.Note = QualityUnreadable, fmt.Sprintf("no FLAC audio in the file (%q)", p.Codec)
		return q
	}
	q.SampleRate, q.BitDepth = p.SampleRate, p.BitDepth
	if p.SampleRate < 44100 || p.BitDepth < 16 {
		q.Verdict, q.Note = QualityLowRes, fmt.Sprintf("the FLAC is %d-bit/%.1f kHz, below CD quality", p.BitDepth, float64(p.SampleRate)/1000)
		return q
	}
	spec, err := spectrum(path)
	if err != nil {
		q.Verdict, q.Note = QualityUnreadable, err.Error()
		return q
	}
	hz, drop := cliff(spec)
	q.CutKHz, q.DropDB = math.Round(hz/100)/10, math.Round(drop)
	if drop >= maxCliffDB {
		q.Verdict, q.Note = QualityLossy, fmt.Sprintf("the FLAC was made from a lossy file: its sound stops at %.1f kHz (drop of %.0f dB)", hz/1000, drop)
		return q
	}
	q.Verdict = QualityReal
	return q
}

// QualityReport is quality.json: every FLAC checked so far, by path. Only explo runs write it.
type QualityReport struct {
	Updated time.Time          `json:"updated"`
	Folder  string             `json:"folder"` // the last folder checked
	Files   map[string]Quality `json:"files"`
}

const qualityFile = "quality.json"

func LoadQuality(dataDir string) (*QualityReport, error) {
	r := &QualityReport{}
	if err := readJSON(filepath.Join(dataDir, qualityFile), r); err != nil {
		return nil, err
	}
	if r.Files == nil {
		r.Files = map[string]Quality{}
	}
	return r, nil
}

// CheckQuality checks every FLAC under folder (subfolders too; hidden ones and the trash are
// skipped) and saves the results to quality.json as it goes. A file checked before and unchanged
// since (same size and time) is not checked again, so a stopped run picks up where it was.
func CheckQuality(folder, dataDir string) (*QualityReport, error) {
	folder = filepath.Clean(folder)
	r, err := LoadQuality(dataDir)
	if err != nil {
		return nil, err
	}
	todo, err := r.update(folder)
	if err != nil {
		return nil, err
	}
	slog.Info("quality: checking FLACs", "folder", folder, "new_or_changed", len(todo))
	jobs, results := make(chan Quality), make(chan Quality)
	for range max(1, runtime.NumCPU()) {
		go func() {
			for q := range jobs {
				res := judge(q.Path)
				res.Size, res.Modified = q.Size, q.Modified
				results <- res
			}
		}()
	}
	go func() {
		for _, q := range todo {
			jobs <- q
		}
		close(jobs)
	}()
	for i := range todo { // the one writer of the report
		q := <-results
		r.Files[q.Path] = q
		if (i+1)%100 == 0 {
			slog.Info("quality: progress", "checked", i+1, "of", len(todo))
			if err := r.save(dataDir); err != nil {
				return r, err
			}
		}
	}
	if err := r.save(dataDir); err != nil {
		return r, err
	}
	logQuality(r.under(folder))
	return r, nil
}

// update forgets files under folder that are gone and returns the FLACs to check: new or changed.
func (r *QualityReport) update(folder string) ([]Quality, error) {
	seen := map[string]bool{}
	var todo []Quality
	err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil && path == folder {
			return err
		}
		if err != nil { // one unreadable folder doesn't stop a library check
			slog.Warn("quality: skipped", "path", path, "err", err.Error())
			return nil
		}
		hidden := strings.HasPrefix(d.Name(), ".") && path != folder
		if d.IsDir() && hidden {
			return filepath.SkipDir
		}
		if d.IsDir() || hidden || !strings.EqualFold(filepath.Ext(path), ".flac") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		seen[path] = true
		if old, ok := r.Files[path]; ok && old.Size == info.Size() && old.Modified.Equal(info.ModTime()) {
			return nil
		}
		todo = append(todo, Quality{Path: path, Size: info.Size(), Modified: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, q := range r.under(folder) {
		if !seen[q.Path] {
			delete(r.Files, q.Path)
		}
	}
	r.Folder, r.Updated = folder, time.Now()
	return todo, nil
}

// under: the checked files inside folder.
func (r *QualityReport) under(folder string) []Quality {
	var out []Quality
	for p, q := range r.Files {
		if p == folder || strings.HasPrefix(p, folder+string(filepath.Separator)) {
			out = append(out, q)
		}
	}
	return out
}

func (r *QualityReport) save(dataDir string) error {
	r.Updated = time.Now()
	return writeJSON(filepath.Join(dataDir, qualityFile), r)
}

func logQuality(files []Quality) {
	count := map[string]int{}
	for _, q := range files {
		count[q.Verdict]++
	}
	slog.Info("quality: done", "flacs", len(files), "real_cd_quality", count[QualityReal], "made_from_lossy", count[QualityLossy],
		"below_cd_quality", count[QualityLowRes], "unreadable", count[QualityUnreadable])
}

package upgrade

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/cmplx"
	"os/exec"
	"strconv"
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

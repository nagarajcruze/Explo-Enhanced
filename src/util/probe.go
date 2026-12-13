package util

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	ffmpeg "github.com/u2takey/ffmpeg-go"
)

// Probed is what ffprobe tells about an audio file.
type Probed struct {
	Seconds    int
	Codec      string            // of the audio stream: "flac", "opus", "mp3", "aac", …
	BitRate    int               // kbps
	SampleRate int               // Hz
	BitDepth   int               // bits per sample of lossless audio; 0 when not reported
	Cover      bool              // has an embedded picture
	Tags       map[string]string // lowercased keys
}

func Probe(path string) (Probed, error) {
	out, err := ffmpeg.Probe(path)
	if err != nil {
		return Probed{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var raw struct {
		Format struct {
			Duration string            `json:"duration"`
			BitRate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			CodecType   string            `json:"codec_type"`
			CodecName   string            `json:"codec_name"`
			SampleRate  string            `json:"sample_rate"`
			Bits        string            `json:"bits_per_raw_sample"`
			Tags        map[string]string `json:"tags"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return Probed{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	secs, _ := strconv.ParseFloat(raw.Format.Duration, 64)
	bps, _ := strconv.Atoi(raw.Format.BitRate)
	p := Probed{Seconds: int(secs + 0.5), BitRate: bps / 1000, Tags: map[string]string{}}
	tagSets := []map[string]string{raw.Format.Tags}
	for _, s := range raw.Streams {
		p.Cover = p.Cover || s.Disposition.AttachedPic == 1
		if s.CodecType == "audio" && p.Codec == "" { // Ogg/Opus keeps its tags on the stream
			p.Codec = s.CodecName
			p.SampleRate, _ = strconv.Atoi(s.SampleRate)
			p.BitDepth, _ = strconv.Atoi(s.Bits)
			tagSets = append(tagSets, s.Tags)
		}
	}
	for _, tags := range tagSets {
		for k, v := range tags {
			p.Tags[strings.ToLower(k)] = v
		}
	}
	return p, nil
}

// recordingID is the MusicBrainz recording ID an uploader already tagged ("MUSICBRAINZ_TRACKID",
// "MusicBrainz Track Id"), or "".
func (p Probed) RecordingID() string {
	for k, v := range p.Tags {
		if strings.NewReplacer(" ", "", "_", "").Replace(k) == "musicbrainztrackid" {
			return v
		}
	}
	return ""
}

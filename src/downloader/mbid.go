package downloader

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"explo/src/models"

	ffmpeg "github.com/u2takey/ffmpeg-go"
)

// probed is what ffprobe tells about a downloaded file.
type probed struct {
	Seconds int
	Tags    map[string]string // lowercased keys
}

func probe(path string) (probed, error) {
	out, err := ffmpeg.Probe(path)
	if err != nil {
		return probed{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var raw struct {
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			CodecType string            `json:"codec_type"`
			Tags      map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return probed{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	secs, _ := strconv.ParseFloat(raw.Format.Duration, 64)
	p := probed{Seconds: int(secs + 0.5), Tags: map[string]string{}}
	tagSets := []map[string]string{raw.Format.Tags}
	for _, s := range raw.Streams {
		if s.CodecType == "audio" { // Ogg/Opus keeps its tags on the stream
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
func (p probed) recordingID() string {
	for k, v := range p.Tags {
		if strings.NewReplacer(" ", "", "_", "").Replace(k) == "musicbrainztrackid" {
			return v
		}
	}
	return ""
}

// mbOnly keeps just the MusicBrainz IDs, so writing it adds them and leaves every other tag alone.
func mbOnly(t models.Track) models.Track {
	return models.Track{File: t.File,
		MusicBrainzTrackID: t.MusicBrainzTrackID, MusicBrainzArtistID: t.MusicBrainzArtistID,
		MusicBrainzAlbumID: t.MusicBrainzAlbumID, MusicBrainzReleaseTrackID: t.MusicBrainzReleaseTrackID,
		MusicBrainzReleaseGroupID: t.MusicBrainzReleaseGroupID, MusicBrainzAlbumArtistID: t.MusicBrainzAlbumArtistID}
}

func clearMBIDs(t *models.Track) {
	t.MusicBrainzTrackID, t.MusicBrainzArtistID, t.MusicBrainzAlbumID = "", "", ""
	t.MusicBrainzReleaseTrackID, t.MusicBrainzReleaseGroupID, t.MusicBrainzAlbumArtistID = "", "", ""
}

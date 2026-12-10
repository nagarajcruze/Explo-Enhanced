package client

import (
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// LibrarySong is a Navidrome song with the listening stats of the logged-in user.
type LibrarySong struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Artist        string `json:"artist"`
	Album         string `json:"album"`
	Duration      int    `json:"duration"` // seconds
	MusicBrainzID string `json:"musicBrainzId"`
	Path          string `json:"path"`
	Suffix        string `json:"suffix"`
	BitRate       int    `json:"bitRate"`
	PlayCount     int    `json:"playCount"`
	Played        string `json:"played"`  // last played (OpenSubsonic), "" when never
	Starred       string `json:"starred"` // when starred, "" when not
	UserRating    int    `json:"userRating"`
}

// SearchLibrary runs search3 for up to count songs, with their stats.
func (c *Subsonic) SearchLibrary(query string, count int) ([]LibrarySong, error) {
	body, err := c.subsonicRequest(fmt.Sprintf("search3?query=%s&f=json&songCount=%d&artistCount=0&albumCount=0", url.QueryEscape(query), count))
	if err != nil {
		return nil, err
	}
	var resp SubResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	return resp.SubsonicResponse.SearchResult3.Song, nil
}

// GetSong returns one song by ID; an error when Navidrome no longer has it.
func (c *Subsonic) GetSong(id string) (LibrarySong, error) {
	body, err := c.subsonicRequest("getSong?id=" + url.QueryEscape(id) + "&f=json")
	if err != nil {
		return LibrarySong{}, err
	}
	var resp SubResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return LibrarySong{}, err
	}
	if resp.SubsonicResponse.Song.ID == "" {
		return LibrarySong{}, fmt.Errorf("song %s not found", id)
	}
	return resp.SubsonicResponse.Song, nil
}

// ScanPoll is how often ScanAndWait asks whether the scan is done.
var ScanPoll = 3 * time.Second

// ScanAndWait starts a library scan and returns once it has finished. A scan only counts once it
// was seen running, or Navidrome reports it ended after it was started.
func (c *Subsonic) ScanAndWait(timeout time.Duration) error {
	admin, err := c.admin()
	if err != nil {
		return err
	}
	started := time.Now()
	body, err := admin.subsonicRequest("startScan?f=json")
	if err != nil {
		return fmt.Errorf("start scan: %w", err)
	}
	var state ScanState
	_ = json.Unmarshal(body, &state)
	seenRunning := state.SubsonicResponse.ScanStatus.Scanning
	for time.Since(started) < timeout {
		time.Sleep(ScanPoll)
		body, err := admin.subsonicRequest("getScanStatus?f=json")
		if err != nil {
			return fmt.Errorf("scan status: %w", err)
		}
		if err := json.Unmarshal(body, &state); err != nil {
			return fmt.Errorf("scan status: %w", err)
		}
		st := state.SubsonicResponse.ScanStatus
		seenRunning = seenRunning || st.Scanning
		if scanDone(st.Scanning, seenRunning, st.LastScan, started) {
			return nil
		}
	}
	return fmt.Errorf("library scan did not finish within %s", timeout)
}

// scanDone: the scan we started is over, because we saw it run, or Navidrome says it ended after
// we started it (2 s of clock difference allowed).
func scanDone(scanning, seenRunning bool, lastScan, started time.Time) bool {
	return !scanning && (seenRunning || !lastScan.Before(started.Add(-2*time.Second)))
}

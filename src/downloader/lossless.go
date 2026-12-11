package downloader

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"explo/src/models"
	"explo/src/util"
)

// LosslessPoll is how often FetchLossless checks a running download.
var LosslessPoll = 5 * time.Second

// FetchLossless downloads a FLAC copy of a song from Soulseek and returns its local path.
// Only files named with the title and the artist or album, within 3 s of the song's length,
// and without a version word the song lacks (live, remix, …) are tried, one after another until
// accept takes one.
func (c *Slskd) FetchLossless(track models.Track, seconds int, accept func(path string) error) (string, error) {
	lc := *c
	lc.Cfg.Filters.Extensions = []string{"flac"}
	lc.Cfg.Filters.MinBitRate = 0 // a FLAC's bit rate says nothing about its quality
	t := track
	t.Duration = seconds * 1000
	if err := lc.QueryTrack(&t); err != nil {
		return "", err
	}
	defer func() {
		if err := lc.deleteSearch(t.ID); err != nil {
			slog.Debug("failed to delete search", "err", err.Error())
		}
	}()
	files, err := lc.losslessFiles(t, seconds)
	if err != nil {
		return "", err
	}
	var last error
	for i, f := range files {
		path, err := lc.fetch(f, &t)
		if err == nil {
			if err = accept(path); err == nil {
				return path, nil
			}
		}
		last = err
		slog.Info("lossless file not used, trying the next one", "attempt", i+1, "file", f.Name, "err", err.Error())
	}
	return "", fmt.Errorf("no FLAC could be downloaded for %s - %s: %w", t.CleanTitle, t.MainArtist, last)
}

// losslessFiles: the FLAC search results that can be the song, best first, at most DownloadAttempts.
func (c *Slskd) losslessFiles(t models.Track, seconds int) ([]File, error) {
	results, err := c.searchResults(t.ID)
	if err != nil {
		return nil, err
	}
	files, err := c.CollectFiles(t, results)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f File) bool { return f.Length <= 0 || util.Abs(f.Length-seconds) > 3 })
	if len(files) == 0 {
		return nil, fmt.Errorf("no FLAC within 3 s of %d s for %s - %s", seconds, t.CleanTitle, t.MainArtist)
	}
	return c.filterFiles(files)
}

// fetch queues one file and waits until it has arrived in SlskdDir.
func (c *Slskd) fetch(f File, t *models.Track) (string, error) {
	if err := c.queueDownload([]File{f}, t); err != nil {
		return "", err
	}
	st, err := c.await(t)
	c.forget(f.Username, st.ID)
	if err != nil {
		return "", err
	}
	name, dir := parsePath(st.Filename)
	path := filepath.Join(c.Cfg.SlskdDir, dir, name)
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("slskd finished the download, but it is not at %s: SLSKD_DIR must be the folder slskd saves downloads to, as Explo sees it", path)
	}
	return path, nil
}

// await polls the transfer until it succeeds, fails, stalls or runs out of time.
func (c *Slskd) await(t *models.Track) (FileStatus, error) {
	stall := time.Duration(c.Cfg.MonitorConfig.StallDuration) * time.Minute
	deadline := time.Now().Add(time.Duration(c.Cfg.MonitorConfig.MaxDuration) * time.Minute)
	var st FileStatus
	lastBytes, lastChange := -1, time.Now()
	for time.Now().Before(deadline) && time.Since(lastChange) < stall {
		time.Sleep(LosslessPoll)
		statuses, err := c.GetDownloadStatus([]*models.Track{t})
		if err != nil {
			continue // not listed yet
		}
		if st = statuses[t.ID]; transferDone(st) {
			return st, nil
		}
		if st.State == "Errored" {
			return st, fmt.Errorf("download failed")
		}
		if st.BytesTransferred != lastBytes {
			lastBytes, lastChange = st.BytesTransferred, time.Now()
		}
	}
	return st, fmt.Errorf("download stalled or took too long")
}

// transferDone is the monitor's test for a finished download.
func transferDone(st FileStatus) bool {
	return (st.BytesRemaining == 0 && st.BytesTransferred != 0) || st.PercentComplete == 100 || strings.Contains(st.State, "Succeeded")
}

// forget removes a transfer from slskd's list; the downloaded file stays.
func (c *Slskd) forget(user, id string) {
	if id == "" {
		return
	}
	if err := c.deleteDownload(user, id); err != nil {
		slog.Debug("failed to remove transfer", "err", err.Error())
	}
}

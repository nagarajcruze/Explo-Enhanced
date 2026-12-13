package downloader

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"explo/src/models"
	"explo/src/util"
)

// LosslessPoll is how often FetchLossless checks a running download.
var LosslessPoll = 5 * time.Second

// FetchLossless downloads a FLAC copy of a song from Soulseek and returns its local path.
// Only files named with the title and the artist or album, within 3 s of the song's length,
// and without a version word the song lacks (live, remix, …) are tried, one after another until
// accept takes one. The searches of losslessSearches run in order until one gives an accepted file.
func (c *Slskd) FetchLossless(track models.Track, seconds int, accept func(path string) error) (string, error) {
	lc := *c
	lc.Cfg.Filters.Extensions = []string{"flac"}
	lc.Cfg.Filters.MinBitRate = 0 // a FLAC's bit rate says nothing about its quality
	t := track
	t.Duration = seconds * 1000
	a := &attempts{tried: map[string]bool{}}
	var last error
	for _, s := range losslessSearches(t) {
		st := t
		st.MainArtist = s.artist // the artist the file's name must have
		id, err := lc.search(s.text)
		if err == nil {
			st.ID = id
			var path string
			if path, err = lc.tryFiles(st, seconds, accept, a); err == nil {
				return path, nil
			}
		}
		last = err
	}
	if a.refused != nil { // why a real file failed says more than "later searches found nothing new"
		last = a.refused
	}
	return "", fmt.Errorf("no FLAC could be downloaded for %s - %s: %w", t.CleanTitle, t.MainArtist, last)
}

// attempts: the files tried so far, as later searches find the same files again, and why the last one failed.
type attempts struct {
	tried   map[string]bool
	refused error
}

type losslessSearch struct {
	text   string // what Soulseek is asked: it finds only files with every word in their path
	artist string // the artist a file's name must have (or the album)
}

// losslessSearches: "Title - Artist", the same with a wildcard artist (the Soulseek server bans
// some names), then searches without the main artist for files named otherwise: "Title Album",
// "Title - <each other credited artist>", and the title alone if it is distinctive (3+ words
// or 12+ letters), so a short title doesn't bring back thousands of other songs.
func losslessSearches(t models.Track) []losslessSearch {
	title, main := t.CleanTitle, t.MainArtist
	out := []losslessSearch{{title + " - " + main, main}, {title + " - " + wildcardArtist(main), main}}
	if album := util.CleanSearchTitle(t.Album); album != "" && !strings.EqualFold(album, title) {
		out = append(out, losslessSearch{title + " " + album, main})
	}
	for _, a := range t.Artists {
		out = append(out, losslessSearch{title + " - " + a, a})
	}
	words := strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(words) >= 3 || len([]rune(strings.Join(words, ""))) >= 12 {
		out = append(out, losslessSearch{title, main})
	}
	seen := map[string]bool{}
	return slices.DeleteFunc(out, func(s losslessSearch) bool {
		k := strings.ToLower(s.text)
		defer func() { seen[k] = true }()
		return seen[k]
	})
}

// tryFiles downloads the search's files that weren't tried yet, one by one, until accept takes one.
func (c *Slskd) tryFiles(t models.Track, seconds int, accept func(path string) error, a *attempts) (string, error) {
	defer func() {
		if err := c.deleteSearch(t.ID); err != nil {
			slog.Debug("failed to delete search", "err", err.Error())
		}
	}()
	files, err := c.losslessFiles(t, seconds, a.tried)
	if err != nil {
		return "", err
	}
	for i, f := range files {
		a.tried[f.Username+"\x00"+f.Name] = true
		path, err := c.fetch(f, &t)
		if err == nil {
			if err = accept(path); err == nil {
				return path, nil
			}
		}
		a.refused = err
		slog.Info("lossless file not used, trying the next one", "attempt", i+1, "file", f.Name, "err", err.Error())
	}
	return "", a.refused
}

// losslessFiles: the FLAC search results not tried yet that can be the song, best first, at most DownloadAttempts.
func (c *Slskd) losslessFiles(t models.Track, seconds int, tried map[string]bool) ([]File, error) {
	results, err := c.searchResults(t.ID)
	if err != nil {
		return nil, err
	}
	files, err := c.CollectFiles(t, results)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f File) bool {
		return f.Length <= 0 || util.Abs(f.Length-seconds) > 3 || tried[f.Username+"\x00"+f.Name]
	})
	if len(files) == 0 {
		return nil, fmt.Errorf("no new FLAC within 3 s of %d s for %s - %s", seconds, t.CleanTitle, t.MainArtist)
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

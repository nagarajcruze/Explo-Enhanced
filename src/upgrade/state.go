package upgrade

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Status of an Explo download, as the dashboard shows it.
const (
	StatusEligible     = "eligible"       // played or starred enough: upgraded on the next run
	StatusWaiting      = "waiting"        // not played enough yet
	StatusLossless     = "lossless"       // already FLAC
	StatusNoAlbum      = "no-album"       // a kept video ("[Unknown Album]"): there is no release to upgrade to
	StatusNotInLibrary = "not-in-library" // Navidrome hasn't got it (not scanned yet?)
	StatusAmbiguous    = "ambiguous"      // several library songs fit: which one's stats are these?
	StatusNever        = "never"          // you excluded it
	StatusFailed       = "failed"         // the last try failed; retried after retryAfter
)

const retryAfter = 7 * 24 * time.Hour

// Song is one file Explo downloaded, with its library stats.
type Song struct {
	Path       string `json:"path"` // relative to DOWNLOAD_DIR
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	Format     string `json:"format"`
	BitRate    int    `json:"bitRate"` // kbps
	Seconds    int    `json:"seconds"`
	LibraryID  string `json:"libraryId,omitempty"`
	Plays      int    `json:"plays"`
	Starred    bool   `json:"starred"`
	Rating     int    `json:"rating"`
	LastPlayed string `json:"lastPlayed,omitempty"`
	Status     string `json:"status"`
	Note       string `json:"note,omitempty"`
}

// Upgrade records one replaced song.
type Upgrade struct {
	From   string    `json:"from"`  // old path, relative to DOWNLOAD_DIR
	To     string    `json:"to"`    // new path, relative to the upgrade folder
	Trash  string    `json:"trash"` // where the old file waits before deletion
	At     time.Time `json:"at"`
	Plays  int       `json:"plays"`
	Title  string    `json:"title"`
	Artist string    `json:"artist"`
	Album  string    `json:"album"`
	MBID   string    `json:"mbid,omitempty"`
	Note   string    `json:"note,omitempty"`
}

type Failure struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// State is upgrades.json: written only by explo runs, read by the web UI.
type State struct {
	Updated  time.Time          `json:"updated"`
	Songs    []Song             `json:"songs"`
	History  []Upgrade          `json:"history"`
	Failures map[string]Failure `json:"failures"`
}

const (
	stateFile = "upgrades.json"
	neverFile = "upgrade-never.json" // written only by the web UI
	lockFile  = "upgrade.lock"
)

func LoadState(dataDir string) (*State, error) {
	st := &State{Failures: map[string]Failure{}}
	if err := readJSON(filepath.Join(dataDir, stateFile), st); err != nil {
		return nil, err
	}
	if st.Failures == nil {
		st.Failures = map[string]Failure{}
	}
	return st, nil
}

func (st *State) save(dataDir string) error {
	return writeJSON(filepath.Join(dataDir, stateFile), st)
}

// LoadNever returns the songs never to upgrade.
func LoadNever(dataDir string) (map[string]bool, error) {
	var paths []string
	if err := readJSON(filepath.Join(dataDir, neverFile), &paths); err != nil {
		return nil, err
	}
	never := map[string]bool{}
	for _, p := range paths {
		never[p] = true
	}
	return never, nil
}

func SaveNever(dataDir string, never map[string]bool) error {
	paths := make([]string, 0, len(never))
	for p, ok := range never {
		if ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return writeJSON(filepath.Join(dataDir, neverFile), paths)
}

// readJSON leaves v as it is when the file doesn't exist yet.
func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces the file whole, so a reader never sees half of it.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// lock keeps two upgrade runs (a schedule and a button press) from working at once.
// The kernel drops the lock when the process ends, however it ends.
func lock(dataDir string) (func(), error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, lockFile), os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another upgrade run is in progress")
	}
	return func() { _ = f.Close() }, nil
}

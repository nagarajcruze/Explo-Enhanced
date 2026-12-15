// Package upgrade replaces the songs Explo downloaded (YouTube audio) with lossless copies from
// Soulseek once you play them often or star them. The new file goes into a library layout
// (AlbumArtist/Album/05 - Title.flac) and keeps its Navidrome ID, so play counts, stars and
// playlists stay with it. Nothing is replaced without proof that the FLAC is the same recording.
package upgrade

import (
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"explo/src/client"
	"explo/src/downloader"
	"explo/src/musicbrainz"
	"explo/src/util"
)

type Config struct {
	Root      string // DOWNLOAD_DIR: everything Explo downloaded
	Dir       string // where upgraded songs go
	DataDir   string // upgrades.json and the never list
	MinPlays  int
	Starred   bool
	MaxPerRun int
	TrashDays int
	Fpcalc    string
}

type Upgrader struct {
	Cfg         Config
	Lib         *client.Subsonic
	Slskd       *downloader.Slskd
	MB          *musicbrainz.Client // nil: no MusicBrainz tags
	ScanTimeout time.Duration
}

// TrashDir holds replaced files until TrashDays have passed. Navidrome skips it (.ndignore).
func (u *Upgrader) TrashDir() string { return filepath.Join(u.Cfg.Root, ".explo-trash") }

var audioExt = map[string]bool{".opus": true, ".ogg": true, ".m4a": true, ".mp3": true, ".aac": true, ".webm": true, ".flac": true, ".wav": true}

var losslessCodec = map[string]bool{"flac": true, "alac": true, "wavpack": true, "ape": true, "tta": true}

// Stats refreshes the play stats of every Explo download and saves them for the dashboard.
func (u *Upgrader) Stats() (*State, error) {
	release, err := lock(u.Cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer release()
	return u.refresh()
}

// Upgrade refreshes the stats, then upgrades the eligible songs (most played first, at most
// MaxPerRun), or only the song at path when one is given, whatever its plays.
func (u *Upgrader) Upgrade(path string) (*State, error) {
	release, err := lock(u.Cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer release()
	u.emptyTrash()
	// Every replacement needs scans; find out now whether we may start one, before touching files.
	if err := u.Lib.ScanAndWait(u.ScanTimeout); err != nil {
		return nil, fmt.Errorf("can't scan the Navidrome library (Explo's user must be an admin, or set ADMIN_SYSTEM_USERNAME/PASSWORD): %w", err)
	}
	st, err := u.refresh()
	if err != nil {
		return nil, err
	}
	if n := u.fillCovers(st.History); n > 0 {
		slog.Info("upgrade: added covers to earlier upgrades", "count", n)
		if err := u.Lib.ScanAndWait(u.ScanTimeout); err != nil {
			slog.Warn("upgrade: scan after adding covers failed", "err", err.Error())
		}
	}
	todo := eligible(st.Songs, u.Cfg.MaxPerRun)
	if path != "" {
		s, err := pick(st.Songs, filepath.Clean(path))
		if err != nil {
			return st, err
		}
		todo = []Song{s}
	}
	slog.Info("upgrade: songs to upgrade", "count", len(todo))
	var last error
	for _, s := range todo {
		up, err := u.upgrade(s)
		st.record(s, up, err)
		last = err
		if err := st.save(u.Cfg.DataDir); err != nil {
			return st, err
		}
	}
	if path != "" && last != nil { // you asked for this song: say why it failed
		return st, fmt.Errorf("%s (%s): %w", todo[0].Title, todo[0].Album, last)
	}
	return st, nil
}

func (u *Upgrader) refresh() (*State, error) {
	st, err := LoadState(u.Cfg.DataDir)
	if err != nil {
		return nil, err
	}
	never, err := LoadNever(u.Cfg.DataDir)
	if err != nil {
		return nil, err
	}
	songs, err := u.songs(never, st.Failures)
	if err != nil {
		return nil, err
	}
	st.Songs, st.Updated = songs, time.Now()
	return st, st.save(u.Cfg.DataDir)
}

// songs walks Explo's downloads, leaving out the upgrade folder, the trash and hidden folders.
func (u *Upgrader) songs(never map[string]bool, failures map[string]Failure) ([]Song, error) {
	var songs []Song
	err := filepath.WalkDir(u.Cfg.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && u.skipDir(path) {
			return filepath.SkipDir
		}
		if d.IsDir() || !audioExt[strings.ToLower(filepath.Ext(path))] || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, err := filepath.Rel(u.Cfg.Root, path)
		if err == nil {
			songs = append(songs, u.song(rel, never, failures))
		}
		return err
	})
	return songs, err
}

// skipDir: the upgrade folder, the trash and hidden folders hold no Explo downloads.
func (u *Upgrader) skipDir(path string) bool {
	path = filepath.Clean(path)
	return path != filepath.Clean(u.Cfg.Root) &&
		(path == filepath.Clean(u.Cfg.Dir) || path == filepath.Clean(u.TrashDir()) || strings.HasPrefix(filepath.Base(path), "."))
}

func (u *Upgrader) song(rel string, never map[string]bool, failures map[string]Failure) Song {
	s := Song{Path: rel, Format: strings.TrimPrefix(strings.ToLower(filepath.Ext(rel)), ".")}
	p, err := util.Probe(filepath.Join(u.Cfg.Root, rel))
	if err != nil {
		s.Status, s.Note = StatusNotInLibrary, "can't read the file"
		return s
	}
	s.Title, s.Artist, s.Album, s.BitRate, s.Seconds = p.Tags["title"], p.Tags["artist"], p.Tags["album"], p.BitRate, p.Seconds
	if p.Codec != "" {
		s.Format = p.Codec
	}
	lib, status, note := u.find(s)
	if lib == nil {
		s.Status, s.Note = status, note
		return s
	}
	s.LibraryID, s.Plays, s.Starred, s.Rating, s.LastPlayed = lib.ID, lib.PlayCount, lib.Starred != "", lib.UserRating, lib.Played
	s.Status = u.classify(s, p.Codec, never, failures)
	if s.Status == StatusFailed {
		s.Note = failures[rel].Reason
	}
	return s
}

func (u *Upgrader) classify(s Song, codec string, never map[string]bool, failures map[string]Failure) string {
	f, failed := failures[s.Path]
	switch {
	case losslessCodec[codec]:
		return StatusLossless
	case noAlbum(s.Album):
		return StatusNoAlbum
	case never[s.Path]:
		return StatusNever
	case failed && time.Since(f.At) < retryAfter:
		return StatusFailed
	case u.Cfg.Starred && s.Starred, u.Cfg.MinPlays > 0 && s.Plays >= u.Cfg.MinPlays:
		return StatusEligible
	}
	return StatusWaiting
}

func noAlbum(album string) bool {
	a := strings.TrimSpace(album)
	return a == "" || strings.EqualFold(a, "[Unknown Album]")
}

// find returns the one Navidrome song that is this file: same title, length (±2 s), format and
// album; the artist and then the path settle a tie. Anything less certain is no match, with the
// status and note that say why.
func (u *Upgrader) find(s Song) (*client.LibrarySong, string, string) {
	if s.Title == "" {
		return nil, StatusNotInLibrary, "the file has no title tag"
	}
	results, err := u.Lib.SearchLibrary(util.CleanSearchTitle(s.Title), 100)
	if err != nil {
		return nil, StatusNotInLibrary, "library search failed: " + err.Error()
	}
	album := s.Album
	if noAlbum(album) {
		album = "[Unknown Album]"
	}
	fit := narrow(results, func(r client.LibrarySong) bool { return sameFile(r, s, album) })
	if len(fit) > 1 {
		fit = narrow(fit, func(r client.LibrarySong) bool {
			return util.AlnumOnly(strings.ToLower(r.Artist)) == util.AlnumOnly(strings.ToLower(s.Artist))
		}, fit...)
	}
	if len(fit) > 1 { // the path is real only with "Report Real Path" on
		fit = narrow(fit, func(r client.LibrarySong) bool {
			return strings.HasSuffix(filepath.ToSlash(r.Path), filepath.ToSlash(s.Path))
		}, fit...)
	}
	switch len(fit) {
	case 0:
		return nil, StatusNotInLibrary, missed(results, s, album)
	case 1:
		return &fit[0], "", ""
	}
	return nil, StatusAmbiguous, fmt.Sprintf("%d library songs fit; turn on \"Report Real Path\" for Explo's player in Navidrome to tell them apart", len(fit))
}

// sameFile: same title, length (±2 s), format and album.
func sameFile(r client.LibrarySong, s Song, album string) bool {
	return util.NormalizeTitle(r.Title) == util.NormalizeTitle(s.Title) && util.Abs(r.Duration-s.Seconds) <= 2 &&
		strings.EqualFold(r.Suffix, filepath.Ext(s.Path)[1:]) && util.NormalizeTitle(r.Album) == util.NormalizeTitle(album)
}

// missed says why no library song is this file: what differs in the closest song with its title.
// It only explains; a near miss is never a match.
func missed(results []client.LibrarySong, s Song, album string) string {
	best, bestDiff := "", 0
	for _, r := range results {
		if util.NormalizeTitle(r.Title) != util.NormalizeTitle(s.Title) {
			continue
		}
		var diff []string
		if util.NormalizeTitle(r.Album) != util.NormalizeTitle(album) {
			diff = append(diff, fmt.Sprintf("album %q (file: %q)", r.Album, album))
		}
		if util.Abs(r.Duration-s.Seconds) > 2 {
			diff = append(diff, fmt.Sprintf("length %d s (file: %d s)", r.Duration, s.Seconds))
		}
		if ext := filepath.Ext(s.Path)[1:]; !strings.EqualFold(r.Suffix, ext) {
			diff = append(diff, fmt.Sprintf("format %s (file: %s)", r.Suffix, ext))
		}
		if best == "" || len(diff) < bestDiff {
			best, bestDiff = fmt.Sprintf("Navidrome's %q differs: %s", r.Title, strings.Join(diff, ", ")), len(diff)
		}
	}
	if best == "" {
		return fmt.Sprintf("Navidrome has no song titled %q (not scanned yet?)", s.Title)
	}
	return best
}

// narrow keeps the songs that pass keep; when none pass, it returns orElse.
func narrow(songs []client.LibrarySong, keep func(client.LibrarySong) bool, orElse ...client.LibrarySong) []client.LibrarySong {
	var kept []client.LibrarySong
	for _, r := range songs {
		if keep(r) {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return orElse
	}
	return kept
}

// eligible: starred first, then the most played, at most max.
func eligible(songs []Song, max int) []Song {
	var out []Song
	for _, s := range songs {
		if s.Status == StatusEligible {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Starred != out[j].Starred {
			return out[i].Starred
		}
		return out[i].Plays > out[j].Plays
	})
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out
}

// pick is a song you asked to upgrade now: allowed whatever its plays, but never one that
// can't be upgraded safely.
func pick(songs []Song, path string) (Song, error) {
	for _, s := range songs {
		if s.Path != path {
			continue
		}
		switch s.Status {
		case StatusLossless, StatusNoAlbum, StatusNotInLibrary, StatusAmbiguous:
			return s, fmt.Errorf("%s can't be upgraded: %s %s", path, s.Status, s.Note)
		}
		return s, nil
	}
	return Song{}, fmt.Errorf("%s is not one of Explo's downloads", path)
}

// record one upgrade's outcome: in the history, or as a failure to retry after a week.
func (st *State) record(s Song, up Upgrade, err error) {
	if err != nil {
		slog.Warn("upgrade: not upgraded", "path", s.Path, "reason", err.Error())
		st.Failures[s.Path] = Failure{At: time.Now(), Reason: err.Error()}
		setStatus(st.Songs, s.Path, StatusFailed, err.Error())
		return
	}
	slog.Info("upgrade: upgraded", "from", up.From, "to", up.To, "plays", up.Plays)
	delete(st.Failures, s.Path)
	st.History = append(st.History, up)
	st.Songs = dropSong(st.Songs, s.Path)
}

func setStatus(songs []Song, path, status, note string) {
	for i := range songs {
		if songs[i].Path == path {
			songs[i].Status, songs[i].Note = status, note
		}
	}
}

func dropSong(songs []Song, path string) []Song {
	out := songs[:0]
	for _, s := range songs {
		if s.Path != path {
			out = append(out, s)
		}
	}
	return out
}

// emptyTrash deletes replaced files older than TrashDays.
func (u *Upgrader) emptyTrash() {
	days, err := os.ReadDir(u.TrashDir())
	if err != nil {
		return
	}
	for _, d := range days {
		day, err := time.ParseInLocation("2006-01-02", d.Name(), time.Local)
		if err != nil || time.Since(day) < time.Duration(u.Cfg.TrashDays)*24*time.Hour {
			continue
		}
		if err := os.RemoveAll(filepath.Join(u.TrashDir(), d.Name())); err != nil {
			slog.Warn("upgrade: could not empty trash", "dir", d.Name(), "err", err.Error())
		}
	}
}

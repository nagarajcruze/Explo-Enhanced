package upgrade

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"explo/src/downloader"
	"explo/src/models"
	"explo/src/musicbrainz"
	"explo/src/util"

	ffmpeg "github.com/u2takey/ffmpeg-go"
)

// upgrade replaces one song in two library scans, because Navidrome only carries a song's ID (and
// so its plays, stars and playlist places) over to a moved file whose tags didn't change:
//  1. the FLAC goes to its new place with the old file's tags, the old file to the trash; scan;
//     the song's ID must now point at the FLAC, or everything is put back;
//  2. the FLAC gets its MusicBrainz tags in place; scan; the ID must still be there.
func (u *Upgrader) upgrade(s Song) (Upgrade, error) {
	p, err := u.prepare(s)
	if p.flac != "" {
		defer removeDownload(p.flac)
	}
	if err != nil {
		return Upgrade{}, err
	}
	if err := u.move(p); err != nil {
		return Upgrade{}, err
	}
	return u.retagMoved(p)
}

// plan is one replacement, worked out before any file moves.
type plan struct {
	song     Song
	oldPath  string            // the Explo download
	trash    string            // where it goes
	flac     string            // the FLAC slskd fetched
	oldTags  map[string]string // the download's tags: the FLAC gets these first
	final    map[string]string // and these after the first scan
	rel      string            // the FLAC's place, under the upgrade folder
	hasCover bool              // the FLAC came with a picture
	dest     string
}

// prepare fetches the FLAC, proves it is the song, and works out its tags and place.
func (u *Upgrader) prepare(s Song) (*plan, error) {
	p := &plan{song: s, oldPath: filepath.Join(u.Cfg.Root, s.Path),
		trash: filepath.Join(u.TrashDir(), time.Now().Format("2006-01-02"), s.Path)}
	old, err := util.Probe(p.oldPath)
	if err != nil {
		return p, err
	}
	p.oldTags = copyTags(old.Tags)
	artists := musicbrainz.Artists(old.Tags["artist"])
	if len(artists) == 0 {
		return p, errors.New("the file has no artist tag")
	}
	// Soulseek needs every search word in the file's path: search the main artist only.
	title := old.Tags["title"]
	track := models.Track{Title: title, CleanTitle: util.CleanSearchTitle(title), Artist: artists[0], MainArtist: artists[0], Artists: artists, Album: old.Tags["album"]}
	var flac util.Probed
	accept := func(path string) error { // a rejected file is deleted, and the next one is tried
		if flac, err = u.verify(old, p.oldPath, path); err != nil {
			removeDownload(path)
		}
		return err
	}
	if p.flac, err = u.Slskd.FetchLossless(track, old.Seconds, accept); err != nil {
		return p, fmt.Errorf("no lossless copy: %w", err)
	}
	p.final = finalTags(p.oldTags, flac.Tags, artists[0], u.lookup(old, artists))
	p.hasCover = flac.Cover
	return p, p.place(u.Cfg.Dir)
}

// lookup asks MusicBrainz for the song; nil when it isn't certain or can't be asked.
func (u *Upgrader) lookup(old util.Probed, artists []string) *musicbrainz.Match {
	if u.MB == nil {
		return nil
	}
	m, err := u.MB.Lookup(musicbrainz.Query{Title: old.Tags["title"], Artists: artists, Album: old.Tags["album"], DurationSec: old.Seconds})
	if err != nil {
		slog.Warn("upgrade: MusicBrainz lookup failed, keeping the file's own album details", "title", old.Tags["title"], "err", err.Error())
	}
	return m
}

// place: AlbumArtist/Album/05 - Title.flac under dir, which must not exist yet.
func (p *plan) place(dir string) error {
	rel, err := downloader.LibraryPath(models.Track{AlbumArtist: p.final["album_artist"], Album: p.final["album"],
		TrackNumber: number(p.final["track"]), CleanTitle: p.final["title"], File: "song.flac"})
	if err != nil {
		return err
	}
	p.rel, p.dest = rel, filepath.Join(dir, rel)
	if _, err := os.Stat(p.dest); err == nil {
		return fmt.Errorf("%s already exists in the library", rel)
	}
	return nil
}

// move is scan 1. The FLAC is written hidden, then both files move back to back, so a Navidrome
// watching the folders sees the old file go and the new one come in one scan.
func (u *Upgrader) move(p *plan) error {
	tmp, err := encodeFLAC(p.flac, p.dest, p.oldTags, "")
	if err != nil {
		return err
	}
	if err := u.toTrash(p.oldPath, p.trash); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p.dest); err != nil {
		_ = os.Remove(tmp)
		_ = os.Rename(p.trash, p.oldPath)
		return err
	}
	if err := u.checkID(p.song, "flac"); err != nil {
		return u.putBack(p, "Navidrome did not keep the song's ID for the FLAC ("+err.Error()+")")
	}
	return nil
}

// retagMoved is scan 2: the MusicBrainz tags, in place. If Navidrome loses the song over them, the
// old tags go back; if it still can't find it, the whole upgrade is undone.
func (u *Upgrader) retagMoved(p *plan) (Upgrade, error) {
	up := Upgrade{From: p.song.Path, To: p.rel, Trash: p.trash, At: time.Now(), Plays: p.song.Plays,
		Title: p.oldTags["title"], Artist: p.oldTags["artist"], Album: p.final["album"]}
	cover, done := u.coverFor(p.hasCover, p.trash, filepath.Dir(p.oldPath), p.final["musicbrainz_albumid"])
	defer done()
	if maps.Equal(p.final, p.oldTags) && cover == "" {
		return up, nil
	}
	err := retag(p.dest, p.final, cover)
	if err != nil && cover != "" { // a picture ffmpeg can't take must not cost the tags
		slog.Warn("upgrade: could not add the cover", "cover", cover, "err", err.Error())
		err = retag(p.dest, p.final, "")
	}
	if err != nil {
		up.Note = "kept the old tags: " + err.Error()
		return up, nil
	}
	if err := u.checkID(p.song, "flac"); err != nil {
		slog.Warn("upgrade: Navidrome lost the song after retagging, restoring the old tags", "path", p.rel, "err", err.Error())
		if err := retag(p.dest, p.oldTags, ""); err == nil && u.checkID(p.song, "flac") == nil {
			up.Note = "kept the old tags: Navidrome lost the song's ID with the new ones"
			return up, nil
		}
		return Upgrade{}, u.putBack(p, "Navidrome lost the song after retagging")
	}
	up.MBID = p.final["musicbrainz_trackid"]
	return up, nil
}

// putBack undoes a move: the FLAC goes, the old file comes back from the trash, and a scan
// gives the song its old file again.
func (u *Upgrader) putBack(p *plan, reason string) error {
	_ = os.Remove(p.dest)
	removeEmptyDirs(filepath.Dir(p.dest), u.Cfg.Dir)
	if err := os.Rename(p.trash, p.oldPath); err != nil {
		return fmt.Errorf("%s, and the old file could not be put back from %s: %w", reason, p.trash, err)
	}
	if err := u.Lib.ScanAndWait(u.ScanTimeout); err != nil {
		return fmt.Errorf("%s; old file put back, but the library scan failed: %w", reason, err)
	}
	return errors.New(reason + "; old file put back")
}

// verify: the FLAC is really FLAC, the same length (±3 s), and the same recording by its sound.
func (u *Upgrader) verify(old util.Probed, oldPath, flac string) (util.Probed, error) {
	p, err := util.Probe(flac)
	if err != nil {
		return p, err
	}
	if p.Codec != "flac" {
		return p, fmt.Errorf("the download is %s, not FLAC", p.Codec)
	}
	if util.Abs(p.Seconds-old.Seconds) > 3 {
		return p, fmt.Errorf("the FLAC is %d s, the song %d s", p.Seconds, old.Seconds)
	}
	a, err := fingerprint(u.Cfg.Fpcalc, oldPath)
	if err != nil {
		return p, err
	}
	b, err := fingerprint(u.Cfg.Fpcalc, flac)
	if err != nil {
		return p, err
	}
	ber := bitErrorRate(a, b)
	if ber > maxBitErrorRate {
		return p, fmt.Errorf("the FLAC sounds like another recording (fingerprint difference %.2f)", ber)
	}
	q := judge(flac)
	if q.Verdict != QualityReal {
		return p, errors.New(q.Note)
	}
	slog.Info("upgrade: FLAC is the same recording, in real CD quality", "fingerprint_difference", fmt.Sprintf("%.3f", ber),
		"sound_drop_db", q.DropDB, "at_khz", q.CutKHz)
	return p, nil
}

// maxBitErrorRate: one recording in two encodings differs by under 0.05; another song by 0.3 to 0.5.
const maxBitErrorRate = 0.15

func fingerprint(fpcalc, path string) ([]uint32, error) {
	out, err := exec.Command(fpcalc, "-raw", "-json", path).Output()
	if err != nil {
		return nil, fmt.Errorf("fpcalc (chromaprint) failed on %s: %w", filepath.Base(path), err)
	}
	var r struct {
		Fingerprint []int64 `json:"fingerprint"`
	}
	if err := json.Unmarshal(out, &r); err != nil || len(r.Fingerprint) == 0 {
		return nil, fmt.Errorf("fpcalc gave no fingerprint for %s", filepath.Base(path))
	}
	fp := make([]uint32, len(r.Fingerprint))
	for i, v := range r.Fingerprint {
		fp[i] = uint32(v)
	}
	return fp, nil
}

// bitErrorRate is the share of differing bits at the best alignment (up to ±10 s), over at
// least half of the shorter fingerprint.
func bitErrorRate(a, b []uint32) float64 {
	const maxShift = 80 // fingerprint items are about 0.124 s
	best := 1.0
	for off := -maxShift; off <= maxShift; off++ {
		diff, n := 0, 0
		for i := range a {
			if j := i + off; j >= 0 && j < len(b) {
				diff += bits.OnesCount32(a[i] ^ b[j])
				n++
			}
		}
		if n > 0 && n >= min(len(a), len(b))/2 {
			best = min(best, float64(diff)/float64(32*n))
		}
	}
	return best
}

// containerTags are about the file, not the song.
var containerTags = map[string]bool{"encoder": true, "major_brand": true, "minor_version": true, "compatible_brands": true,
	"creation_time": true, "handler_name": true, "vendor_id": true, "language": true}

// copyTags keeps the song's tags, with MP3's "MusicBrainz Track Id" spelled the FLAC way
// ("musicbrainz_trackid"), so Navidrome reads the same values from the new file.
func copyTags(tags map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range tags {
		if containerTags[k] {
			continue
		}
		if rest, ok := strings.CutPrefix(k, "musicbrainz "); ok {
			k = "musicbrainz_" + strings.ReplaceAll(rest, " ", "")
		}
		out[k] = v
	}
	return out
}

// finalTags: the old tags, with MusicBrainz's album, album artist, track number and IDs when it
// matched; otherwise the album artist falls back to the artist, and the track number to the
// FLAC's own when it comes from the same album.
func finalTags(old, flacTags map[string]string, mainArtist string, m *musicbrainz.Match) map[string]string {
	t := maps.Clone(old)
	if m != nil {
		applyMatch(t, m)
	}
	if t["album_artist"] == "" {
		t["album_artist"] = mainArtist
	}
	if number(t["track"]) == 0 && number(flacTags["track"]) > 0 && t["album"] != "" &&
		util.NormalizeTitle(flacTags["album"]) == util.NormalizeTitle(t["album"]) {
		t["track"] = flacTags["track"]
	}
	return t
}

func applyMatch(t map[string]string, m *musicbrainz.Match) {
	set := func(k, v string) {
		if v != "" {
			t[k] = v
		}
	}
	set("album", m.Album)
	set("album_artist", m.AlbumArtist)
	set("musicbrainz_trackid", m.RecordingID)
	set("musicbrainz_albumid", m.ReleaseID)
	set("musicbrainz_artistid", m.ArtistID)
	set("musicbrainz_albumartistid", m.AlbumArtistID)
	set("musicbrainz_releasegroupid", m.ReleaseGroupID)
	set("musicbrainz_releasetrackid", m.ReleaseTrackID)
	if m.TrackNumber > 0 {
		t["track"] = strconv.Itoa(m.TrackNumber)
	}
	if m.DiscNumber > 0 && m.DiscTotal > 1 {
		t["disc"] = strconv.Itoa(m.DiscNumber)
	}
}

// number reads "5", "05" or "5/12".
func number(tag string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(tag, "/", 2)[0]))
	return n
}

// encodeFLAC copies the audio (and picture) of src, with exactly these tags, to a hidden file next to
// dst (libraries skip hidden files) and returns its path. A cover (an image, or an audio file with
// a picture) replaces src's picture.
func encodeFLAC(src, dst string, tags map[string]string, cover string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(dst), ".explo-"+filepath.Base(dst))
	meta := make([]string, 0, len(tags))
	for k, v := range tags {
		meta = append(meta, k+"="+v)
	}
	opts := ffmpeg.KwArgs{"map": "0", "map_metadata": "-1", "c": "copy", "metadata": meta, "loglevel": "error"}
	inputs := []*ffmpeg.Stream{ffmpeg.Input(src)}
	if cover != "" { // ffmpeg-go maps the selected streams itself: src's audio, the cover's picture
		inputs = []*ffmpeg.Stream{ffmpeg.Input(src).Audio(), ffmpeg.Input(cover).Video()}
		delete(opts, "map")
		opts["disposition:v:0"] = "attached_pic"
	}
	if err := util.WriteMetadata(inputs, "", tmp, opts); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// retag rewrites a FLAC's tags (and, given a cover, its picture) in place.
func retag(path string, tags map[string]string, cover string) error {
	tmp, err := encodeFLAC(path, path, tags, cover)
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (u *Upgrader) toTrash(path, trash string) error {
	if err := os.MkdirAll(filepath.Dir(trash), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(u.TrashDir(), ".ndignore"), nil, 0644); err != nil {
		return err
	}
	return os.Rename(path, trash)
}

// checkID: after a scan, the library song must still exist, now as this format, with its plays.
func (u *Upgrader) checkID(s Song, suffix string) error {
	if err := u.Lib.ScanAndWait(u.ScanTimeout); err != nil {
		return err
	}
	got, err := u.Lib.GetSong(s.LibraryID)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got.Suffix, suffix) {
		return fmt.Errorf("the song is still %s", got.Suffix)
	}
	if got.PlayCount < s.Plays {
		return fmt.Errorf("plays went from %d to %d", s.Plays, got.PlayCount)
	}
	return nil
}

// removeDownload deletes the FLAC slskd fetched (it was copied) and its folder if now empty.
func removeDownload(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Debug("upgrade: could not remove download", "path", path, "err", err.Error())
	}
	_ = os.Remove(filepath.Dir(path))
}

// removeEmptyDirs removes dir and its empty parents, up to (not including) root.
func removeEmptyDirs(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root) && os.Remove(dir) == nil {
		dir = filepath.Dir(dir)
	}
}

// coverArtArchive serves front covers by MusicBrainz release ID.
var coverArtArchive = "https://coverartarchive.org"

// coverFor finds a picture for a FLAC without one, in the order: the old file's own picture, the
// cover next to the old file (YouTube downloads keep theirs in cover.jpg: Opus can't hold one), and
// Cover Art Archive's front cover of the MusicBrainz release. "" when it has one or none is found;
// done removes a downloaded cover.
func (u *Upgrader) coverFor(hasCover bool, oldFile, oldDir, releaseID string) (cover string, done func()) {
	done = func() {}
	if hasCover {
		return "", done
	}
	if p, err := util.Probe(oldFile); err == nil && p.Cover {
		return oldFile, done
	}
	for _, name := range []string{"cover.jpg", "folder.jpg", "cover.png"} {
		if path := filepath.Join(oldDir, name); isFile(path) {
			return path, done
		}
	}
	if releaseID == "" {
		return "", done
	}
	dir, err := os.MkdirTemp("", "explo-cover-")
	if err != nil {
		return "", done
	}
	done = func() { _ = os.RemoveAll(dir) }
	if _, path := util.DownloadCover(coverArtArchive+"/release/"+releaseID+"/front-500", dir); isFile(path) {
		return path, done
	}
	return "", done
}

// fillCovers gives earlier upgrades that have no picture one, the way coverFor finds it (upgrades
// before the cover fix lost the cover.jpg of their old folder). Returns how many were changed.
func (u *Upgrader) fillCovers(history []Upgrade) int {
	n := 0
	for _, h := range history {
		path := filepath.Join(u.Cfg.Dir, h.To)
		p, err := util.Probe(path)
		if err != nil || p.Cover {
			continue
		}
		cover, done := u.coverFor(false, h.Trash, filepath.Dir(filepath.Join(u.Cfg.Root, h.From)), p.Tags["musicbrainz_albumid"])
		if cover != "" {
			if err := retag(path, copyTags(p.Tags), cover); err != nil {
				slog.Warn("upgrade: could not add the cover", "path", h.To, "err", err.Error())
			} else {
				n++
			}
		}
		done()
	}
	return n
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

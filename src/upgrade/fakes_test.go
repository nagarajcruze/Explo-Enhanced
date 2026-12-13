package upgrade

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"explo/src/client"
	"explo/src/config"
	"explo/src/downloader"
	"explo/src/util"
)

// fakeNavidrome scans a real folder the way Navidrome does: a moved file keeps its song ID
// (and plays) when its tags, its PID or its path without extension match the missing file;
// a folder with .ndignore is skipped; a missing file's song comes back if the file does.
type fakeNavidrome struct {
	root      string
	keepMoves bool // false: a Navidrome that loses IDs on moves
	realPath  bool // "Report Real Path" on; otherwise paths are made up, as Navidrome does by default
	loseRetag bool // a file retagged in place becomes a new song (the risk scan 2 guards against)
	mu        sync.Mutex
	songs     map[string]*ndSong // by ID
	next      int
}

type ndSong struct {
	id, path string // path relative to root
	tags     map[string]string
	seconds  int
	suffix   string
	plays    int
	starred  bool
	missing  bool
}

var ndWord = regexp.MustCompile(`[\p{L}\d]+`)

func newFakeNavidrome(t *testing.T, root string) (*fakeNavidrome, *client.Subsonic) {
	nd := &fakeNavidrome{root: root, keepMoves: true, songs: map[string]*ndSong{}}
	srv := httptest.NewServer(http.HandlerFunc(nd.serve))
	t.Cleanup(srv.Close)
	nd.scan()
	return nd, client.NewSubsonic(config.ClientConfig{URL: srv.URL}, util.NewHttp(util.HttpClientConfig{Timeout: 5}))
}

func (nd *fakeNavidrome) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp := map[string]any{"status": "ok"}
	switch strings.TrimPrefix(r.URL.Path, "/rest/") {
	case "search3":
		var songs []map[string]any
		nd.mu.Lock()
		for _, s := range nd.songs {
			if !s.missing && nd.matches(s, q.Get("query")) {
				songs = append(songs, s.json(nd.realPath))
			}
		}
		nd.mu.Unlock()
		resp["searchResult3"] = map[string]any{"song": songs}
	case "getSong":
		nd.mu.Lock()
		s := nd.songs[q.Get("id")]
		nd.mu.Unlock()
		if s == nil || s.missing {
			resp = map[string]any{"status": "failed", "error": map[string]any{"code": 70, "message": "Song not found"}}
		} else {
			resp["song"] = s.json(nd.realPath)
		}
	case "startScan", "getScanStatus":
		if strings.HasSuffix(r.URL.Path, "startScan") {
			nd.scan()
		}
		resp["scanStatus"] = map[string]any{"scanning": false, "lastScan": time.Now().Format(time.RFC3339Nano)}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": resp})
}

// matches: every query word starts a word of the title, artist or album (like Navidrome).
func (nd *fakeNavidrome) matches(s *ndSong, query string) bool {
	words := ndWord.FindAllString(strings.ToLower(s.tags["title"]+" "+s.tags["artist"]+" "+s.tags["album"]), -1)
	for _, q := range ndWord.FindAllString(strings.ToLower(query), -1) {
		found := false
		for _, w := range words {
			found = found || strings.HasPrefix(w, q)
		}
		if !found {
			return false
		}
	}
	return true
}

func (s *ndSong) json(realPath bool) map[string]any {
	album := s.tags["album"]
	if album == "" {
		album = "[Unknown Album]"
	}
	path := s.tags["artist"] + "/" + album + "/" + s.tags["title"] + "." + s.suffix
	if realPath {
		path = s.path
	}
	j := map[string]any{"id": s.id, "title": s.tags["title"], "artist": s.tags["artist"], "album": album,
		"duration": s.seconds, "suffix": s.suffix, "playCount": s.plays, "path": path}
	if s.starred {
		j["starred"] = "2026-12-01T10:00:00Z"
	}
	return j
}

func (nd *fakeNavidrome) scan() {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	found := map[string]util.Probed{}
	_ = filepath.WalkDir(nd.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if _, err := os.Stat(filepath.Join(path, ".ndignore")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !audioExt[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		if p, err := util.Probe(path); err == nil {
			rel, _ := filepath.Rel(nd.root, path)
			found[rel] = p
		}
		return nil
	})
	byPath := map[string]*ndSong{}
	for _, s := range nd.songs {
		if !s.missing || byPath[s.path] == nil {
			byPath[s.path] = s
		}
	}
	var gone []*ndSong // vanished in this scan
	for _, s := range nd.songs {
		if _, ok := found[s.path]; !ok && !s.missing {
			gone = append(gone, s)
		}
	}
	skip := map[*ndSong]bool{} // lost or claimed in this scan
	for rel, p := range found {
		s := byPath[rel]
		if s != nil && !s.missing && nd.loseRetag && !sameTags(s.tags, p.Tags) {
			s.missing, skip[s] = true, true
			s = nil
		}
		if s == nil && nd.keepMoves {
			s = nd.matchMissing(rel, p, gone, skip)
		}
		if s == nil {
			nd.next++
			s = &ndSong{id: fmt.Sprintf("nd-%d", nd.next)}
			nd.songs[s.id] = s
		}
		skip[s] = true
		s.path, s.tags, s.seconds, s.suffix, s.missing = rel, p.Tags, p.Seconds, strings.TrimPrefix(filepath.Ext(rel), "."), false
	}
	for _, g := range gone {
		if !skip[g] {
			g.missing = true
		}
	}
}

// matchMissing finds the song a new file is: one that vanished in this scan or is missing from
// an earlier one, with the same tags, PID, or path without extension.
func (nd *fakeNavidrome) matchMissing(rel string, p util.Probed, gone []*ndSong, skip map[*ndSong]bool) *ndSong {
	candidates := append([]*ndSong{}, gone...)
	for _, s := range nd.songs {
		if s.missing {
			candidates = append(candidates, s)
		}
	}
	for _, g := range candidates {
		if !skip[g] && (sameTags(g.tags, p.Tags) || pid(g.tags) == pid(p.Tags) ||
			strings.TrimSuffix(g.path, filepath.Ext(g.path)) == strings.TrimSuffix(rel, filepath.Ext(rel))) {
			return g
		}
	}
	return nil
}

var songTags = []string{"title", "artist", "album", "album_artist", "track", "disc", "musicbrainz_trackid", "musicbrainz_albumid"}

func sameTags(a, b map[string]string) bool {
	for _, k := range songTags {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}

// pid is Navidrome's default track identity: musicbrainz_trackid|albumid,discnumber,tracknumber,title.
func pid(t map[string]string) string {
	if t["musicbrainz_trackid"] != "" {
		return t["musicbrainz_trackid"]
	}
	album := t["musicbrainz_albumid"]
	if album == "" {
		aa := t["album_artist"]
		if aa == "" {
			aa = t["artist"]
		}
		album = aa + "\x00" + t["album"]
	}
	return strings.Join([]string{album, t["disc"], t["track"], t["title"]}, "\x00")
}

func (nd *fakeNavidrome) song(rel string) *ndSong {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	for _, s := range nd.songs {
		if s.path == rel && !s.missing {
			return s
		}
	}
	return nil
}

func (nd *fakeNavidrome) byID(id string) *ndSong {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return nd.songs[id]
}

// peerLog is what the fake Soulseek was asked: its searches and downloads, in order.
type peerLog struct {
	mu        sync.Mutex
	searches  []string
	downloads []string
}

func (l *peerLog) Searches() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.searches)
}

func (l *peerLog) Downloads() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.downloads)
}

var nonWord = regexp.MustCompile(`[^\pL\pN]+`)

// soulseekFinds is Soulseek's rule: every search word is a whole word of the path, and
// "*eva" is any word containing "eva".
func soulseekFinds(query, path string) bool {
	words := nonWord.Split(strings.ToLower(path), -1)
	for _, q := range strings.Fields(strings.ToLower(query)) {
		wild := strings.HasPrefix(q, "*")
		if q = nonWord.ReplaceAllString(q, ""); q == "" {
			continue // "-"
		}
		if !slices.ContainsFunc(words, func(w string) bool { return w == q || wild && strings.Contains(w, q) }) {
			return false
		}
	}
	return true
}

// fakeSoulseek is slskd with one peer sharing the given files (Soulseek name -> local file).
// A search finds the files with every search word in their name, as Soulseek does.
// A queued download arrives at once in slskdDir/<remote folder>/<name>.
func fakeSoulseek(t *testing.T, slskdDir string, share map[string]string) (*downloader.Slskd, *peerLog) {
	var done []map[string]any
	log := &peerLog{}
	found := func(id string) []string { // the shared names a search finds, in name order
		n, _ := strconv.Atoi(strings.TrimPrefix(id, "search-"))
		if n < 1 || n > len(log.searches) {
			return nil
		}
		return slices.DeleteFunc(slices.Sorted(maps.Keys(share)), func(name string) bool { return !soulseekFinds(log.searches[n-1], name) })
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.mu.Lock()
		defer log.mu.Unlock()
		p := r.URL.Path
		id, rest, _ := strings.Cut(strings.TrimPrefix(p, "/api/v0/searches/"), "/")
		switch {
		case r.Method == http.MethodPost && p == "/api/v0/searches":
			var req downloader.SearchPayload
			_ = json.NewDecoder(r.Body).Decode(&req)
			log.searches = append(log.searches, req.SearchText)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprintf("search-%d", len(log.searches))})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v0/searches/") && rest == "":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "isComplete": true, "fileCount": len(found(id))})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v0/searches/") && rest == "responses":
			var files []map[string]any
			for _, name := range found(id) {
				local := share[name]
				pr, _ := util.Probe(local)
				st, _ := os.Stat(local)
				files = append(files, map[string]any{"filename": name, "size": st.Size(), "extension": strings.TrimPrefix(filepath.Ext(local), "."),
					"length": pr.Seconds, "bitDepth": 16})
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{"username": "peer", "fileCount": len(files), "hasFreeUploadSlot": true, "files": files}})
		case r.Method == http.MethodPost && p == "/api/v0/transfers/downloads/peer":
			var req []struct {
				Filename string `json:"filename"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			name := req[0].Filename
			log.downloads = append(log.downloads, name)
			parts := strings.Split(strings.ReplaceAll(name, `\`, "/"), "/")
			dst := filepath.Join(slskdDir, parts[len(parts)-2], parts[len(parts)-1])
			if err := copyFile(share[name], dst); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			done = append(done, map[string]any{"id": fmt.Sprintf("dl-%d", len(done)+1), "filename": name, "state": "Completed, Succeeded",
				"bytesTransferred": 1, "bytesRemaining": 0, "percentComplete": 100})
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && p == "/api/v0/transfers/downloads":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"username": "peer", "directories": []map[string]any{{"directory": "x", "files": done}}}})
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := downloader.NewSlskd(config.Slskd{URL: srv.URL, SlskdDir: slskdDir, DownloadAttempts: 3, Retry: 1,
		Filters:       config.Filters{Extensions: []string{"flac", "mp3"}, MinBitDepth: 8, FilterList: []string{"live", "remix", "instrumental"}},
		MonitorConfig: config.SlskdMon{StallDuration: 1, MaxDuration: 1}}, "")
	c.AddHeader()
	return c, log
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

// fakeFpcalc is chromaprint's fpcalc (-raw -json) built on ffmpeg's chromaprint muxer.
func fakeFpcalc(t *testing.T) string {
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-muxers").Output(); err != nil || !strings.Contains(string(out), "chromaprint") {
		t.Skip("ffmpeg without chromaprint")
	}
	path := filepath.Join(t.TempDir(), "fpcalc")
	script := `#!/usr/bin/env python3
import json, struct, subprocess, sys
raw = subprocess.run(["ffmpeg", "-v", "error", "-i", sys.argv[-1], "-t", "120", "-f", "chromaprint", "-fp_format", "raw", "-"],
                     capture_output=True, check=True).stdout
print(json.dumps({"duration": 0, "fingerprint": list(struct.unpack("<%dI" % (len(raw) // 4), raw))}))
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// song writes seconds of "music" (pink noise with a beat; seed picks the song) to path.
func song(t *testing.T, path string, seed, seconds int, tags ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	args := []string{"-v", "error", "-y", "-f", "lavfi", "-i",
		fmt.Sprintf("anoisesrc=seed=%d:color=pink:r=44100,volume='0.5+0.5*sin(2*PI*%d*t)':eval=frame,lowpass=f=3000", seed, seed+1),
		"-t", fmt.Sprint(seconds), "-ac", "2"}
	if strings.HasSuffix(path, ".opus") {
		args = append(args, "-c:a", "libopus", "-b:a", "96k")
	}
	for _, tag := range tags {
		args = append(args, "-metadata", tag)
	}
	if out, err := exec.Command("ffmpeg", append(args, path)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

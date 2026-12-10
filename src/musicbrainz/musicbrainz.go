// Package musicbrainz finds the MusicBrainz recording of a downloaded song, so its tags carry
// MusicBrainz IDs (exact scrobbles in ListenBrainz, stable identity in Navidrome).
// It returns no match rather than a doubtful one: a wrong ID is worse than none.
package musicbrainz

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"explo/src/models"
	"explo/src/util"
)

// Query describes the song to look up. Duration is the real length of the downloaded file.
type Query struct {
	Title       string
	Artists     []string
	Album       string
	DurationSec int
}

// Match is a confident recording match, with one of its releases.
type Match struct {
	RecordingID    string
	ArtistID       string
	ReleaseID      string
	ReleaseTrackID string
	ReleaseGroupID string
	AlbumArtistID  string
	Album          string
	AlbumArtist    string
	TrackNumber    int
	TrackTotal     int
	DiscNumber     int
	DiscTotal      int
	Year           int
}

type artistCredit struct {
	Name   string `json:"name"`
	Artist struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

type release struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Status       string         `json:"status"`
	Date         string         `json:"date"`
	ArtistCredit []artistCredit `json:"artist-credit"`
	ReleaseGroup struct {
		ID          string `json:"id"`
		PrimaryType string `json:"primary-type"`
	} `json:"release-group"`
	Media []struct {
		Position   int `json:"position"`
		TrackCount int `json:"track-count"`
		Track      []struct {
			ID     string `json:"id"`
			Number string `json:"number"`
		} `json:"track"`
	} `json:"media"`
}

type recording struct {
	ID           string         `json:"id"`
	Score        int            `json:"score"`
	Title        string         `json:"title"`
	Length       int            `json:"length"` // ms
	ArtistCredit []artistCredit `json:"artist-credit"`
	Releases     []release      `json:"releases"`
}

type searchResponse struct {
	Recordings []recording `json:"recordings"`
}

const (
	minScore    = 80
	lengthSlack = 3 // seconds
)

// Client talks to musicbrainz.org at most once a second, as its rules require.
type Client struct {
	HTTP    *util.HttpClient
	BaseURL string
	Retries int
	mu      sync.Mutex
	last    time.Time
	wait    time.Duration
}

func New(httpClient *util.HttpClient) *Client {
	return &Client{HTTP: httpClient, BaseURL: "https://musicbrainz.org/ws/2", Retries: 4, wait: 1100 * time.Millisecond}
}

// Lookup returns the confident match for q, or nil when there is none.
func (c *Client) Lookup(q Query) (*Match, error) {
	if q.Title == "" || len(q.Artists) == 0 || q.DurationSec <= 0 {
		return nil, nil
	}
	lucene := fmt.Sprintf(`recording:"%s" AND artist:"%s"`, escape(util.CleanSearchTitle(q.Title)), escape(q.Artists[0]))
	body, err := c.get("/recording/?fmt=json&limit=25&query=" + url.QueryEscape(lucene))
	if err != nil {
		return nil, err
	}
	var resp searchResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("musicbrainz: bad response: %w", err)
	}
	return choose(q, resp.Recordings), nil
}

func (c *Client) get(path string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		c.mu.Lock()
		if d := time.Until(c.last.Add(c.wait)); d > 0 {
			time.Sleep(d)
		}
		c.last = time.Now()
		c.mu.Unlock()
		body, err := c.HTTP.MakeRequest("GET", c.BaseURL+path, nil, nil)
		if err == nil {
			return body, nil
		}
		lastErr = err
		// 503 means "busy, slow down": back off and retry; anything else is final.
		if !strings.Contains(err.Error(), "got 503") {
			break
		}
		time.Sleep(c.wait * time.Duration(2<<attempt))
	}
	return nil, fmt.Errorf("musicbrainz: %w", lastErr)
}

var luceneSpecial = regexp.MustCompile(`([+\-!(){}\[\]^"~*?:\\/]|&&|\|\|)`)

func escape(s string) string { return luceneSpecial.ReplaceAllString(s, `\$1`) }

// choose picks the one recording that is certainly the song: the same title (tags aside), one of
// its artists, the same length within 3 s, and no other language. When several different
// recordings qualify, the one on the song's own album wins; if that doesn't settle it, no match.
func choose(q Query, recs []recording) *Match {
	var ok []pick
	seen := map[string]bool{}
	for _, r := range recs {
		if rels, fits := fit(q, r); fits && !seen[r.ID] {
			seen[r.ID] = true
			ok = append(ok, pick{r, bestRelease(rels, q.Album)})
		}
	}
	if len(ok) > 1 && q.Album != "" {
		ok = onAlbum(ok, q.Album)
	}
	if len(ok) != 1 {
		if len(ok) > 1 {
			slog.Debug("musicbrainz: several recordings fit, keeping none", "title", q.Title, "count", len(ok))
		}
		return nil
	}
	return toMatch(ok[0].rec, ok[0].rel)
}

type pick struct {
	rec recording
	rel *release
}

// fit: is r the song, and on which of its releases (those not in another language)?
func fit(q Query, r recording) ([]*release, bool) {
	if !sameSong(q, r) {
		return nil, false
	}
	lang := util.Language(q.Title, q.Album)
	if l := util.Language(r.Title); l != "" && l != lang {
		return nil, false
	}
	var rels []*release
	for i := range r.Releases {
		if l := util.Language(r.Releases[i].Title); l == "" || l == lang {
			rels = append(rels, &r.Releases[i])
		}
	}
	// every release says it's another language: a dub
	return rels, len(r.Releases) == 0 || len(rels) > 0
}

// sameSong: a good search score, the same title (tags aside), length within 3 s, and credited artists.
func sameSong(q Query, r recording) bool {
	return r.Score >= minScore && util.NormalizeTitle(r.Title) == util.NormalizeTitle(q.Title) &&
		util.Abs(r.Length/1000-q.DurationSec) <= lengthSlack && credited(r.ArtistCredit, artistSet(q.Artists))
}

// onAlbum keeps the recordings on the song's album. MusicBrainz keeps duplicate recordings of
// one song (same title, artist, length and album): of those, the one on the most releases.
func onAlbum(ok []pick, album string) []pick {
	var on []pick
	for _, p := range ok {
		if p.rel != nil && sameAlbum(p.rel.Title, album) {
			on = append(on, p)
		}
	}
	sort.SliceStable(on, func(i, j int) bool { return len(on[i].rec.Releases) > len(on[j].rec.Releases) })
	return on[:min(len(on), 1)]
}

func bestRelease(rels []*release, album string) *release {
	var best *release
	for _, r := range rels {
		switch {
		case album != "" && sameAlbum(r.Title, album):
			return r
		case best == nil, best.Status != "Official" && r.Status == "Official":
			best = r
		}
	}
	return best
}

func toMatch(r recording, rel *release) *Match {
	m := &Match{RecordingID: r.ID}
	if len(r.ArtistCredit) > 0 {
		m.ArtistID = r.ArtistCredit[0].Artist.ID
	}
	if rel == nil {
		return m
	}
	m.ReleaseID, m.Album, m.ReleaseGroupID = rel.ID, rel.Title, rel.ReleaseGroup.ID
	credit := rel.ArtistCredit
	if len(credit) == 0 {
		credit = r.ArtistCredit
	}
	if len(credit) > 0 {
		m.AlbumArtist, m.AlbumArtistID = credit[0].Artist.Name, credit[0].Artist.ID
	}
	if len(rel.Date) >= 4 {
		m.Year, _ = strconv.Atoi(rel.Date[:4])
	}
	m.DiscTotal = len(rel.Media)
	if len(rel.Media) > 0 {
		med := rel.Media[0]
		m.DiscNumber, m.TrackTotal = med.Position, med.TrackCount
		if len(med.Track) > 0 {
			m.ReleaseTrackID = med.Track[0].ID
			m.TrackNumber, _ = strconv.Atoi(med.Track[0].Number) // "A1" (vinyl) stays 0
		}
	}
	return m
}

// ApplyIDs copies only the MusicBrainz IDs into the track.
func (m *Match) ApplyIDs(t *models.Track) {
	t.MusicBrainzTrackID = m.RecordingID
	t.MusicBrainzArtistID = m.ArtistID
	t.MusicBrainzAlbumID = m.ReleaseID
	t.MusicBrainzReleaseTrackID = m.ReleaseTrackID
	t.MusicBrainzReleaseGroupID = m.ReleaseGroupID
	t.MusicBrainzAlbumArtistID = m.AlbumArtistID
}

// Apply copies the IDs, album, album artist and track position into the track, keeping the
// track's own title and artist.
func (m *Match) Apply(t *models.Track) {
	m.ApplyIDs(t)
	if m.Album != "" {
		t.Album = m.Album
	}
	if m.AlbumArtist != "" {
		t.AlbumArtist = m.AlbumArtist
	}
	t.TrackNumber, t.TrackTotal, t.DiscNumber, t.DiscTotal = m.TrackNumber, m.TrackTotal, m.DiscNumber, m.DiscTotal
	if m.Year > 0 {
		t.OriginalYear = m.Year
	}
}

var artistSep = regexp.MustCompile(`(?i)\s*(?:,|;|&|/|\s(?:feat\.?|ft\.?|x|and|with)\s)\s*`)

// Artists splits "A, B & C feat. D" into names.
func Artists(s string) []string {
	var out []string
	for _, a := range artistSep.Split(s, -1) {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func artistSet(names []string) map[string]bool {
	set := map[string]bool{}
	for _, n := range names {
		for _, a := range Artists(n) {
			if k := util.AlnumOnly(strings.ToLower(a)); k != "" {
				set[k] = true
			}
		}
	}
	return set
}

// credited: every artist on the recording is one of ours, or at least two are. Dubs share the
// composer but not the singers ("Hukum" Telugu: Anirudh + Dinker Kalvala + Bhaskarabhatla).
func credited(credit []artistCredit, ours map[string]bool) bool {
	shared := 0
	for _, c := range credit {
		if ours[util.AlnumOnly(strings.ToLower(c.Name))] || ours[util.AlnumOnly(strings.ToLower(c.Artist.Name))] {
			shared++
		}
	}
	return shared > 0 && (shared == len(credit) || shared >= 2)
}

// sameAlbum: "Jailer" and "Jailer (Original Motion Picture Soundtrack)" are the same album.
func sameAlbum(a, b string) bool {
	x, y := util.NormalizeTitle(a), util.NormalizeTitle(b)
	if x == "" && y == "" { // symbol-only titles: Ed Sheeran's "+", "×", "÷"
		return strings.TrimSpace(a) != "" && strings.TrimSpace(a) == strings.TrimSpace(b)
	}
	if len(x) < 4 || len(y) < 4 {
		return x == y
	}
	return strings.Contains(x, y) || strings.Contains(y, x)
}

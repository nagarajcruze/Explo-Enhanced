package upgrade

import (
	"path/filepath"
	"slices"
	"testing"
)

// When "Title - Artist" finds nothing, the next searches drop the artist: the album, each other
// credited artist, then a distinctive title alone. The first FLAC that passes every check is used.
func TestUpgradeSearchesFurtherWhenTheArtistFindsNothing(t *testing.T) {
	const (
		first    = "Hukum - Thalaivar Alappara - Anirudh Ravichander"
		wildcard = "Hukum - Thalaivar Alappara - *nirudh Ravichander"
		album    = "Hukum - Thalaivar Alappara Jailer"
		singer   = "Hukum - Thalaivar Alappara - Shilpa Rao"
		alone    = "Hukum - Thalaivar Alappara"
	)
	for _, tc := range []struct {
		name, shared string
		artist       string
		searches     []string
	}{
		{"by the album", `@@music\Tamil OST\Jailer\05 - Hukum - Thalaivar Alappara.flac`, "Anirudh Ravichander",
			[]string{first, wildcard, album}},
		{"by another singer", `@@music\Shilpa Rao\Hukum - Thalaivar Alappara.flac`, "Anirudh Ravichander, Shilpa Rao",
			[]string{first, wildcard, album, singer}},
		// Soulseek matches whole words: "Anirudh" isn't a word of "AnirudhRavichander", but the
		// name still has the artist, so the title alone finds a file that passes.
		{"by the title alone", `@@music\AnirudhRavichander\Hukum - Thalaivar Alappara.flac`, "Anirudh Ravichander",
			[]string{first, wildcard, album, alone}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := filepath.Join(t.TempDir(), "hukum.flac")
			song(t, peer, 1, 207)
			w := newWorld(t, map[string]string{tc.shared: peer}, "")
			song(t, filepath.Join(w.music, hukumOpus), 1, 207, "title=Hukum - Thalaivar Alappara", "artist="+tc.artist, "album=Jailer")
			w.library(t)
			w.play(t, hukumOpus, 5, false)

			st, err := w.up.Upgrade("")
			if err != nil {
				t.Fatal(err)
			}
			if len(st.History) != 1 {
				t.Fatalf("not upgraded: %+v", st.Failures)
			}
			if got := w.peer.Searches(); !slices.Equal(got, tc.searches) {
				t.Fatalf("searches:\n got %q\nwant %q", got, tc.searches)
			}
		})
	}
}

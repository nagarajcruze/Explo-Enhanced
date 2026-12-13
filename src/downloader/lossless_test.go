package downloader

import (
	"slices"
	"testing"

	"explo/src/models"
)

func TestLosslessSearches(t *testing.T) {
	for _, tc := range []struct {
		title, album string
		artists      []string
		want         []string
	}{
		{"Karupputhan Enakku Pidicha", "Vetrikodi Kattu", []string{"Deva"},
			[]string{"Karupputhan Enakku Pidicha - Deva", "Karupputhan Enakku Pidicha - *eva", "Karupputhan Enakku Pidicha Vetrikodi Kattu", "Karupputhan Enakku Pidicha"}},
		// Two words, 9 letters: never searched alone. Only the main artist gets a wildcard search.
		{"Rowdy Baby", "Maari 2", []string{"Dhanush", "Dhee"},
			[]string{"Rowdy Baby - Dhanush", "Rowdy Baby - *hanush", "Rowdy Baby Maari 2", "Rowdy Baby - Dhee"}},
		// One long word (12+ letters) is distinctive. No album, or the album is the title: no album search.
		{"Thalaivarananda", "", []string{"Anirudh Ravichander"},
			[]string{"Thalaivarananda - Anirudh Ravichander", "Thalaivarananda - *nirudh Ravichander", "Thalaivarananda"}},
		{"Kaavaalaa", "Kaavaalaa", []string{"Anirudh Ravichander", "Shilpa Rao", "Anirudh Ravichander"},
			[]string{"Kaavaalaa - Anirudh Ravichander", "Kaavaalaa - *nirudh Ravichander", "Kaavaalaa - Shilpa Rao"}},
		// The album's "(Original Motion Picture Soundtrack)" would hide most files.
		{"Hukum - Thalaivar Alappara", "Jailer (Original Motion Picture Soundtrack)", []string{"Anirudh Ravichander"},
			[]string{"Hukum - Thalaivar Alappara - Anirudh Ravichander", "Hukum - Thalaivar Alappara - *nirudh Ravichander",
				"Hukum - Thalaivar Alappara Jailer", "Hukum - Thalaivar Alappara"}},
	} {
		tr := models.Track{CleanTitle: tc.title, Album: tc.album, MainArtist: tc.artists[0], Artists: tc.artists}
		var got []string
		for _, s := range losslessSearches(tr) {
			got = append(got, s.text)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", tc.title, got, tc.want)
		}
	}
}

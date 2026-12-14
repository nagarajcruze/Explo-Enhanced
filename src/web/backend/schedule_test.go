package backend

import "testing"

func TestPlaylistID(t *testing.T) {
	for flags, want := range map[string]string{
		"--playlist custom-92f86e9d":                         "custom-92f86e9d",
		"--playlist custom-92f86e9d --replace-playlist=false": "custom-92f86e9d",
		"--playlist=custom-92f86e9d":                          "custom-92f86e9d",
		"-p custom-92f86e9d":                                  "custom-92f86e9d",
		"--playlist weekly-jams":                              "",
		"--upgrade":                                           "",
		"":                                                    "",
	} {
		if got := playlistID(flags); got != want {
			t.Errorf("playlistID(%q) = %q, want %q", flags, got, want)
		}
	}
}

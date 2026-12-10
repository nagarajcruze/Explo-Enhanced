package downloader

import "explo/src/models"

// mbOnly keeps just the MusicBrainz IDs, so writing it adds them and leaves every other tag alone.
func mbOnly(t models.Track) models.Track {
	return models.Track{File: t.File,
		MusicBrainzTrackID: t.MusicBrainzTrackID, MusicBrainzArtistID: t.MusicBrainzArtistID,
		MusicBrainzAlbumID: t.MusicBrainzAlbumID, MusicBrainzReleaseTrackID: t.MusicBrainzReleaseTrackID,
		MusicBrainzReleaseGroupID: t.MusicBrainzReleaseGroupID, MusicBrainzAlbumArtistID: t.MusicBrainzAlbumArtistID}
}

func clearMBIDs(t *models.Track) {
	t.MusicBrainzTrackID, t.MusicBrainzArtistID, t.MusicBrainzAlbumID = "", "", ""
	t.MusicBrainzReleaseTrackID, t.MusicBrainzReleaseGroupID, t.MusicBrainzAlbumArtistID = "", "", ""
}

package spec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
)

// TestTrackChildAlbumByTags checks that the tag-based views report each track's
// own embedded album tag, so a folder holding tracks from several albums lists
// each one under its real album. Tracks without an album tag of their own keep
// falling back to their album's tag title.
func TestTrackChildAlbumByTags(t *testing.T) {
	t.Parallel()

	album := &db.Album{
		ID:        1,
		LeftPath:  "artist/",
		RightPath: "Folder Album A",
	}
	album.TagTitle = "Folder Album A"

	newTrack := func(tagAlbum string) *spec.TrackRow {
		return &spec.TrackRow{Track: db.Track{
			ID:       2,
			Filename: "track-0.flac",
			Album:    album,
			AlbumID:  album.ID,
			TagAlbum: tagAlbum,
		}}
	}

	assert.Equal(t, "Single B", spec.NewTrackByTags("", newTrack("Single B"), album).Album)
	assert.Equal(t, "Folder Album A", spec.NewTrackByTags("", newTrack(""), album).Album)
}

// TestTrackChildAlbumByFolderUsesFolderName pins browse-by-folder to the
// filesystem. That mode describes where a file lives, so the folder name is the
// truth and a track's own album tag must not leak into folder listings, even
// when the album's tag title differs from the folder name.
func TestTrackChildAlbumByFolderUsesFolderName(t *testing.T) {
	t.Parallel()

	album := &db.Album{
		ID:        1,
		LeftPath:  "artist/",
		RightPath: "Folder Album A",
	}
	album.TagTitle = "Tagged Album Title"

	child := spec.NewTCTrackByFolder(&spec.TrackRow{Track: db.Track{
		ID:       2,
		Filename: "track-0.flac",
		Album:    album,
		AlbumID:  album.ID,
		TagAlbum: "Single B",
	}}, album)
	assert.Equal(t, "Folder Album A", child.Album)
}

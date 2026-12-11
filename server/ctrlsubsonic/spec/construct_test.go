package spec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
)

// TestTrackChildAlbumPerTrackTag checks that a track reports its own embedded
// album tag, so a folder holding tracks from several albums lists each one
// under its real album. Tracks without an album tag of their own keep falling
// back to their parent folder, which is the pre-existing behaviour.
func TestTrackChildAlbumPerTrackTag(t *testing.T) {
	t.Parallel()

	newFolder := func() *db.Album {
		album := &db.Album{
			ID:        1,
			LeftPath:  "artist/",
			RightPath: "Folder Album A",
		}
		album.TagTitle = "Folder Album A"
		return album
	}
	newTrack := func(album *db.Album, tagAlbum string) *spec.TrackRow {
		return &spec.TrackRow{Track: db.Track{
			ID:       2,
			Filename: "track-0.flac",
			Album:    album,
			AlbumID:  album.ID,
			TagAlbum: tagAlbum,
		}}
	}

	tests := []struct {
		name     string
		tagAlbum string
		want     string
	}{
		{
			name:     "own tag wins over folder album",
			tagAlbum: "Single B",
			want:     "Single B",
		},
		{
			name:     "empty tag falls back to folder album",
			tagAlbum: "",
			want:     "Folder Album A",
		},
	}

	for _, test := range tests {
		t.Run(test.name+"/by folder", func(t *testing.T) {
			t.Parallel()
			album := newFolder()
			child := spec.NewTCTrackByFolder(newTrack(album, test.tagAlbum), album)
			assert.Equal(t, test.want, child.Album)
		})
		t.Run(test.name+"/by tags", func(t *testing.T) {
			t.Parallel()
			album := newFolder()
			child := spec.NewTrackByTags("", newTrack(album, test.tagAlbum), album)
			assert.Equal(t, test.want, child.Album)
		})
	}
}

// TestTrackChildAlbumFolderFallback pins the folder view fallback to the folder
// name rather than the album's tag title, matching what the parent album row in
// the same listing reports.
func TestTrackChildAlbumFolderFallback(t *testing.T) {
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
	}}, album)
	assert.Equal(t, "Folder Album A", child.Album)

	byTags := spec.NewTrackByTags("", &spec.TrackRow{Track: db.Track{
		ID:       2,
		Filename: "track-0.flac",
		Album:    album,
		AlbumID:  album.ID,
	}}, album)
	assert.Equal(t, "Tagged Album Title", byTags.Album)
}

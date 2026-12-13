//nolint:goconst,errorlint
package scanner_test

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jinzhu/gorm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.senan.xyz/gonic/deps"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/mockfs"
	"go.senan.xyz/gonic/scanner"
	"go.senan.xyz/gonic/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

func TestTableCounts(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	var tracks int
	assert.NoError(t, m.DB().Model(&db.Track{}).Count(&tracks).Error) // not all tracks
	assert.Equal(t, tracks, m.NumTracks())

	var albums int
	assert.NoError(t, m.DB().Model(&db.Album{}).Count(&albums).Error) // not all albums
	assert.Equal(t, albums, 13)                                       // not all albums

	var artists int
	assert.NoError(t, m.DB().Model(&db.Artist{}).Count(&artists).Error) // not all artists
	assert.Equal(t, artists, 3)                                         // not all artists
}

func TestWithExcludePattern(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithExcludePattern(t, "\\/artist-1\\/|track-0.flac$")

	m.AddItems()
	m.ScanAndClean()

	var tracks int
	assert.NoError(t, m.DB().Model(&db.Track{}).Count(&tracks).Error) // not all tracks
	assert.Equal(t, tracks, 12)

	var albums int
	assert.NoError(t, m.DB().Model(&db.Album{}).Count(&albums).Error) // not all albums
	assert.Equal(t, albums, 10)                                       // not all albums

	var artists int
	assert.NoError(t, m.DB().Model(&db.Artist{}).Count(&artists).Error) // not all artists
	assert.Equal(t, artists, 2)                                         // not all artists
}

func TestIgnoreMarker(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	os.WriteFile(filepath.Join(m.TmpDir(), "artist-1", ".gonicignore"), nil, 0o600)
	os.WriteFile(filepath.Join(m.TmpDir(), "artist-0", "album-0", ".gonicignore"), nil, 0o600)
	m.ScanAndClean()

	var tracks int
	assert.NoError(t, m.DB().Model(&db.Track{}).Count(&tracks).Error)
	assert.Equal(t, 15, tracks)

	var albums int
	assert.NoError(t, m.DB().Model(&db.Album{}).Count(&albums).Error)
	assert.Equal(t, 8, albums)

	var artists int
	assert.NoError(t, m.DB().Model(&db.Artist{}).Count(&artists).Error)
	assert.Equal(t, 2, artists)

	assert.Equal(t, gorm.ErrRecordNotFound, m.DB().Where("left_path=? AND right_path=?", "artist-1/", "album-0").Find(&db.Album{}).Error) // nested folder is ignored too
}

func TestParentID(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	var nullParentAlbums []*db.Album
	assert.NoError(t, m.DB().Where("parent_id IS NULL").Find(&nullParentAlbums).Error) // one parent_id=NULL which is root folder
	assert.Equal(t, 1, len(nullParentAlbums))                                          // one parent_id=NULL which is root folder
	assert.Equal(t, "", nullParentAlbums[0].LeftPath)
	assert.Equal(t, ".", nullParentAlbums[0].RightPath)

	assert.Equal(t, gorm.ErrRecordNotFound, m.DB().Where("id=parent_id").Find(&db.Album{}).Error) // no self-referencing albums

	var album db.Album
	var parent db.Album
	assert.NoError(t, m.DB().Find(&album, "left_path=? AND right_path=?", "artist-0/", "album-0").Error) // album has parent ID
	assert.NoError(t, m.DB().Find(&parent, "right_path=?", "artist-0").Error)                            // album has parent ID
	assert.Equal(t, parent.ID, album.ParentID)                                                           // album has parent ID
}

func TestUpdatedCover(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()
	m.AddCover("artist-0/album-0/cover.jpg")
	m.ScanAndClean()

	var album db.Album
	assert.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-0/", "album-0").Find(&album).Error) // album has cover
	assert.Equal(t, album.Cover, "cover.jpg")                                                                  // album has cover
}

func TestCoverBeforeTracks(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddCover("artist-2/album-2/cover.jpg")
	m.ScanAndClean()
	m.AddItems()
	m.ScanAndClean()

	var album db.Album
	assert.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-2/", "album-2").Find(&album).Error) // album has cover
	assert.Equal(t, "cover.jpg", album.Cover)                                                                  // album has cover

	var albumArtist db.Artist
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Where("album_credits.album_id=?", album.ID).Find(&albumArtist).Error) // album has cover
	assert.Equal(t, "artist-2", albumArtist.Name)                                                                                                                                                         // album artist

	var tracks []*db.Track
	assert.NoError(t, m.DB().Where("album_id=?", album.ID).Find(&tracks).Error) // album has tracks
	assert.Equal(t, 3, len(tracks))                                             // album has tracks
}

// https://github.com/sentriz/gonic/issues/638
func TestAlbumArtistsClearedWhenFolderLosesTracks(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	loosePath := "artist-0/fusion.flac"
	nestedPath := "artist-0/album-0/track-0.flac"

	m.SetTrack(loosePath, func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, "artist-0")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "artist-0")
		normtag.Set(tags.Tags, normtag.Album, "Fusion Firespace")
		normtag.Set(tags.Tags, normtag.Title, "Fusion Firespace")
	})

	m.ScanAndClean()

	var albumArtistCount int
	require.NoError(t, m.DB().Model(db.AlbumCredit{}).Where("role=?", db.RoleAlbumArtist).Count(&albumArtistCount).Error)
	require.Equal(t, 1, albumArtistCount)

	m.Move(loosePath, nestedPath)

	m.ScanAndClean()

	var postAlbumArtistCount int
	require.NoError(t, m.DB().Model(db.AlbumCredit{}).Where("role=?", db.RoleAlbumArtist).Count(&postAlbumArtistCount).Error)
	require.Equal(t, 1, postAlbumArtistCount)
}

func TestUpdatedTags(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.SetTrack("artist-10/album-10/track-10.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, "artist")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "album-artist")
		normtag.Set(tags.Tags, normtag.Album, "album")
		normtag.Set(tags.Tags, normtag.Title, "title")
	})

	m.ScanAndClean()

	var track db.Track
	assert.NoError(t, m.DB().Preload("Album").Where("filename=?", "track-10.flac").Find(&track).Error) // track has tags
	assert.Equal(t, "artist", track.TagTrackArtist)                                                    // track has tags
	assert.Equal(t, "album", track.Album.TagTitle)                                                     // track has tags
	assert.Equal(t, "title", track.TagTitle)                                                           // track has tags
	var trackArtistA db.Artist
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Where("album_credits.album_id=?", track.AlbumID).Limit(1).Find(&trackArtistA).Error) // updated has tags
	assert.Equal(t, "album-artist", trackArtistA.Name)                                                                                                                                                                   // track has tags

	m.SetTrack("artist-10/album-10/track-10.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, "artist-upd")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "album-artist-upd")
		normtag.Set(tags.Tags, normtag.Album, "album-upd")
		normtag.Set(tags.Tags, normtag.Title, "title-upd")
	})

	m.ScanAndClean()

	var updated db.Track
	assert.NoError(t, m.DB().Preload("Album").Where("filename=?", "track-10.flac").Find(&updated).Error) // updated has tags
	assert.Equal(t, track.ID, updated.ID)                                                                // updated has tags
	assert.Equal(t, "artist-upd", updated.TagTrackArtist)                                                // updated has tags
	assert.Equal(t, "album-upd", updated.Album.TagTitle)                                                 // updated has tags
	assert.Equal(t, "title-upd", updated.TagTitle)                                                       // updated has tags

	var trackArtistB db.Artist
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Where("album_credits.album_id=?", track.AlbumID).Limit(1).Find(&trackArtistB).Error) // updated has tags
	assert.Equal(t, "album-artist-upd", trackArtistB.Name)                                                                                                                                                               // updated has tags
}

// https://github.com/sentriz/gonic/issues/225
func TestUpdatedAlbumGenre(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Genre, "gen-a;gen-b")
	})

	m.ScanAndClean()

	var album db.Album
	assert.NoError(t, m.DB().Preload("Genres").Where("left_path=? AND right_path=?", "artist-0/", "album-0").Find(&album).Error)
	assert.Equal(t, []string{"gen-a", "gen-b"}, genreStrings(album))

	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Genre, "gen-a-upd;gen-b-upd")
	})

	m.ScanAndClean()

	var updated db.Album
	assert.NoError(t, m.DB().Preload("Genres").Where("left_path=? AND right_path=?", "artist-0/", "album-0").Find(&updated).Error)
	assert.Equal(t, []string{"gen-a-upd", "gen-b-upd"}, genreStrings(updated))
}

func TestParseTagMappings(t *testing.T) {
	t.Parallel()

	mappings, err := scanner.ParseTagMappings("VERSION=albumversion, version=MUSICBRAINZ_ALBUMCOMMENT")
	assert.NoError(t, err)
	assert.Equal(t, []scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
		{Field: "version", Raws: []string{"MUSICBRAINZ_ALBUMCOMMENT"}},
	}, mappings)

	mappings, err = scanner.ParseTagMappings("")
	assert.NoError(t, err)
	assert.Empty(t, mappings)

	_, err = scanner.ParseTagMappings("version")
	assert.Error(t, err)
	_, err = scanner.ParseTagMappings("=albumversion")
	assert.Error(t, err)
	_, err = scanner.ParseTagMappings("version=")
	assert.Error(t, err)
}

func TestValidateTagMappings(t *testing.T) {
	t.Parallel()

	assert.NoError(t, scanner.ValidateTagMappings([]scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
	}))

	err := scanner.ValidateTagMappings([]scanner.TagMapping{
		{Field: "release_type", Raws: []string{"RELEASETYPE"}},
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "version")
}

func TestTagMappingEndToEnd(t *testing.T) {
	t.Parallel()

	scanVersion := func(t *testing.T, mappings []scanner.TagMapping, path string, cb func(*mockfs.TagInfo)) string {
		t.Helper()
		m := mockfs.NewWithTagMappings(t, mappings)
		m.SetTrack(path, cb)
		m.ScanAndClean()
		var album db.Album
		assert.NoError(t, m.DB().Where("right_path=?", filepath.Base(filepath.Dir(path))).Find(&album).Error)
		return album.TagVersion
	}

	setBasic := func(info *mockfs.TagInfo, album, artist, title string) {
		normtag.Set(info.Tags, normtag.Album, album)
		normtag.Set(info.Tags, normtag.AlbumArtist, artist)
		normtag.Set(info.Tags, normtag.Title, title)
	}

	versionMapping := scanner.TagMapping{Field: "version", Raws: []string{"ALBUMVERSION"}}

	t.Run("user tag overlays default", func(t *testing.T) {
		t.Parallel()
		// the mock default fixture carries MusicBrainzAlbumComment "Deluxe Edition"
		assert.Equal(t, "Remastered 2019", scanVersion(t, []scanner.TagMapping{versionMapping}, "artist-a/album-a/track-a.flac", func(info *mockfs.TagInfo) {
			setBasic(info, "album-a", "artist-a", "track-a")
			normtag.Set(info.Tags, "ALBUMVERSION", "Remastered 2019")
		}))
	})

	t.Run("user tag absent falls back to default", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Deluxe Edition", scanVersion(t, []scanner.TagMapping{versionMapping}, "artist-b/album-b/track-b.flac", func(info *mockfs.TagInfo) {
			setBasic(info, "album-b", "artist-b", "track-b")
		}))
	})

	t.Run("raw tag matched case-insensitively", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Case Mapped", scanVersion(t, []scanner.TagMapping{
			{Field: "version", Raws: []string{"albumversion"}},
		}, "artist-c/album-c/track-c.flac", func(info *mockfs.TagInfo) {
			setBasic(info, "album-c", "artist-c", "track-c")
			normtag.Set(info.Tags, "ALBUMVERSION", "Case Mapped")
		}))
	})

	t.Run("first-listed raw wins", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "first", scanVersion(t, []scanner.TagMapping{
			{Field: "version", Raws: []string{"FIRST_TAG"}},
			{Field: "version", Raws: []string{"SECOND_TAG"}},
		}, "artist-d/album-d/track-d.flac", func(info *mockfs.TagInfo) {
			setBasic(info, "album-d", "artist-d", "track-d")
			normtag.Set(info.Tags, "FIRST_TAG", "first")
			normtag.Set(info.Tags, "SECOND_TAG", "second")
		}))
	})
}

func TestTagMappingPendingLifecycle(t *testing.T) {
	t.Parallel()

	dbc, err := db.NewMock(deps.DBDriverOptions())
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, dbc.Close())
	})

	mappings := []scanner.TagMapping{{Field: "version", Raws: []string{"ALBUMVERSION"}}}

	s := scanner.New(nil, dbc, nil, nil, "", false, nil, mappings, false)
	_, err = s.ScanAndClean(scanner.ScanOptions{})
	require.NoError(t, err)
	assert.True(t, s.TagMappingsPending(), "changed mappings should await a full scan")

	_, err = s.ScanAndClean(scanner.ScanOptions{IsFull: true})
	require.NoError(t, err)
	assert.False(t, s.TagMappingsPending(), "full scan should apply the mappings")

	stored, err := dbc.GetSetting(db.TagMappings)
	require.NoError(t, err)
	assert.Equal(t, "version=ALBUMVERSION", stored)

	again := scanner.New(nil, dbc, nil, nil, "", false, nil, mappings, false)
	_, err = again.ScanAndClean(scanner.ScanOptions{})
	require.NoError(t, err)
	assert.False(t, again.TagMappingsPending(), "unchanged mappings should not re-prompt")

	autoDBC, err := db.NewMock(deps.DBDriverOptions())
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, autoDBC.Close())
	})
	auto := scanner.New(nil, autoDBC, nil, nil, "", false, nil, mappings, true)
	_, err = auto.ScanAndClean(scanner.ScanOptions{})
	require.NoError(t, err)
	assert.False(t, auto.TagMappingsPending(), "auto scan should apply changed mappings immediately")
	storedAuto, err := autoDBC.GetSetting(db.TagMappings)
	require.NoError(t, err)
	assert.Equal(t, "version=ALBUMVERSION", storedAuto)
}

func genreStrings(album db.Album) []string {
	var strs []string
	for _, genre := range album.Genres {
		strs = append(strs, genre.Name)
	}
	return strs
}

func TestDeleteAlbum(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	assert.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-2/", "album-2").Find(&db.Album{}).Error) // album exists

	m.RemoveAll("artist-2/album-2")
	m.ScanAndClean()

	assert.Equal(t, m.DB().Where("left_path=? AND right_path=?", "artist-2/", "album-2").Find(&db.Album{}).Error, gorm.ErrRecordNotFound) // album doesn't exist
}

func TestDeleteArtist(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	assert.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-2/", "album-2").Find(&db.Album{}).Error) // album exists

	m.RemoveAll("artist-2")
	m.ScanAndClean()

	assert.Equal(t, m.DB().Where("left_path=? AND right_path=?", "artist-2/", "album-2").Find(&db.Album{}).Error, gorm.ErrRecordNotFound) // album doesn't exist
	assert.Equal(t, m.DB().Where("name=?", "artist-2").Find(&db.Artist{}).Error, gorm.ErrRecordNotFound)                                  // artist doesn't exist
}

func TestArtistMusicBrainzID(t *testing.T) {
	t.Parallel()

	const (
		mbidA = "11111111-1111-1111-1111-111111111111"
		mbidB = "22222222-2222-2222-2222-222222222222"
	)

	setArtist := func(m *mockfs.MockFS, path, name, mbid string) {
		m.SetTrack(path, func(info *mockfs.TagInfo) {
			normtag.Set(info.Tags, normtag.Artist, name)
			normtag.Set(info.Tags, normtag.AlbumArtist, name)
			normtag.Set(info.Tags, normtag.Album, filepath.Base(filepath.Dir(path)))
			normtag.Set(info.Tags, normtag.Title, filepath.Base(path))
			if mbid != "" {
				normtag.Set(info.Tags, normtag.MusicBrainzArtistID, mbid)
				normtag.Set(info.Tags, normtag.MusicBrainzAlbumArtistID, mbid)
			}
		})
	}

	t.Run("separation and merge", func(t *testing.T) {
		t.Parallel()
		m := mockfs.New(t)

		setArtist(m, "a/album/track.flac", "Foo", mbidA)
		setArtist(m, "b/album/track.flac", "Foo", mbidB)
		setArtist(m, "c/album/track.flac", "Foo", "") // attaches to one of the above by name, no third row
		m.ScanAndClean()

		var foos []*db.Artist
		require.NoError(t, m.DB().Where("name=?", "Foo").Find(&foos).Error)
		require.Len(t, foos, 2)

		mbids := map[string]bool{}
		for _, a := range foos {
			mbids[a.MusicBrainzID] = true
		}
		assert.True(t, mbids[mbidA])
		assert.True(t, mbids[mbidB])
	})

	t.Run("rescan with new mbid claims the existing name-only row", func(t *testing.T) {
		t.Parallel()
		m := mockfs.New(t)

		setArtist(m, "a/album/track.flac", "Foo", "")
		m.ScanAndClean()

		var before db.Artist
		require.NoError(t, m.DB().Where("name=?", "Foo").First(&before).Error)
		assert.Empty(t, before.MusicBrainzID)

		setArtist(m, "a/album/track.flac", "Foo", mbidA)
		m.ScanAndClean()

		var after db.Artist
		require.NoError(t, m.DB().Where("name=?", "Foo").First(&after).Error)
		assert.Equal(t, before.ID, after.ID, "existing row should be adopted, not replaced")
		assert.Equal(t, mbidA, after.MusicBrainzID)
	})

	t.Run("untagged prefers a row with an mbid over an older blank row", func(t *testing.T) {
		t.Parallel()
		m := mockfs.New(t)

		setArtist(m, "a/album/track.flac", "Foo", mbidB)
		setArtist(m, "b/album/track.flac", "Foo", mbidA)
		m.ScanAndClean()

		require.NoError(t, m.DB().Model(db.Artist{}).Where("music_brainz_id=?", mbidB).Update("music_brainz_id", "").Error)
		setArtist(m, "a/album/track.flac", "Foo", "1234567")
		m.ScanAndClean()

		var foos []*db.Artist
		require.NoError(t, m.DB().Where("name=?", "Foo").Find(&foos).Error)
		require.Len(t, foos, 1)
		assert.Equal(t, mbidA, foos[0].MusicBrainzID)
	})

	t.Run("within-track propagation disambiguates same-name credits", func(t *testing.T) {
		t.Parallel()
		m := mockfs.New(t)

		// seed two distinct "Foo" rows. mbidB scanned first so its row has the lowest id;
		// a permissive name lookup for an untagged "Foo" would land there.
		setArtist(m, "seed-a/album/track.flac", "Foo", mbidB)
		setArtist(m, "seed-b/album/track.flac", "Foo", mbidA)
		m.ScanAndClean()

		// later track credits "Foo" as ARTIST with mbidA, and "Foo" as REMIXER without an mbid.
		// without within-track propagation the remixer would fall back to lowest-id (mbidB).
		// with propagation it should pick up mbidA from this track's ARTIST tag.
		m.SetTrack("later/album/track.flac", func(info *mockfs.TagInfo) {
			normtag.Set(info.Tags, normtag.Artist, "Foo")
			normtag.Set(info.Tags, normtag.AlbumArtist, "Foo")
			normtag.Set(info.Tags, normtag.Album, "album")
			normtag.Set(info.Tags, normtag.Title, "track")
			normtag.Set(info.Tags, normtag.MusicBrainzArtistID, mbidA)
			normtag.Set(info.Tags, normtag.MusicBrainzAlbumArtistID, mbidA)
			normtag.Set(info.Tags, normtag.Remixer, "Foo")
		})
		m.ScanAndClean()

		var fooA db.Artist
		require.NoError(t, m.DB().Where("music_brainz_id=?", mbidA).First(&fooA).Error)
		var fooB db.Artist
		require.NoError(t, m.DB().Where("music_brainz_id=?", mbidB).First(&fooB).Error)
		require.Less(t, fooB.ID, fooA.ID, "test setup: mbidB row must have the lower id")

		var remixerArtistIDs []int
		require.NoError(t, m.DB().
			Model(&db.TrackCredit{}).
			Where("role=?", db.RoleRemixer).
			Pluck("artist_id", &remixerArtistIDs).Error)
		assert.Equal(t, []int{fooA.ID}, remixerArtistIDs, "remixer should attach to the mbidA row via within-track context, not lowest-id (mbidB)")
	})

	t.Run("joined name with multiple mbids stays its own artist", func(t *testing.T) {
		t.Parallel()
		m := mockfs.New(t)

		// a plain "John Coltrane" track establishes the mbidA row, scanned first (dirs are walked in order)
		setArtist(m, "a-coltrane/album/track.flac", "John Coltrane", mbidA)

		// a collaboration track has a single joined name but two mbids (the ARTISTS field isn't written).
		// naively pairing name[0] with mbid[0] attaches mbidA and merges this credit into "John Coltrane"
		m.SetTrack("b-collab/album/track.flac", func(info *mockfs.TagInfo) {
			normtag.Set(info.Tags, normtag.Artist, "John Coltrane with Eric Dolphy")
			normtag.Set(info.Tags, normtag.AlbumArtist, "John Coltrane with Eric Dolphy")
			normtag.Set(info.Tags, normtag.Album, "Evenings at the Village Gate")
			normtag.Set(info.Tags, normtag.Title, "My Favorite Things")
			normtag.Set(info.Tags, normtag.MusicBrainzArtistID, mbidA, mbidB)
			normtag.Set(info.Tags, normtag.MusicBrainzAlbumArtistID, mbidA, mbidB)
		})
		m.ScanAndClean()

		var collab db.Album
		require.NoError(t, m.DB().Where("tag_title=?", "Evenings at the Village Gate").First(&collab).Error)

		var artistNames []string
		require.NoError(t, m.DB().
			Model(&db.Artist{}).
			Joins("JOIN track_credits ON track_credits.artist_id = artists.id").
			Joins("JOIN tracks ON tracks.id = track_credits.track_id").
			Where("tracks.album_id=? AND track_credits.role=?", collab.ID, db.RoleArtist).
			Pluck("artists.name", &artistNames).Error)
		assert.Equal(t, []string{"John Coltrane with Eric Dolphy"}, artistNames)
	})
}

func TestGenres(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	albumGenre := func(artist, album, genre string) error {
		return m.DB().
			Where("albums.left_path=? AND albums.right_path=? AND genres.name=?", artist, album, genre).
			Joins("JOIN albums ON albums.id=album_genres.album_id").
			Joins("JOIN genres ON genres.id=album_genres.genre_id").
			Find(&db.AlbumGenre{}).
			Error
	}
	isAlbumGenre := func(artist, album, genreName string) {
		assert.NoError(t, albumGenre(artist, album, genreName))
	}
	isAlbumGenreMissing := func(artist, album, genreName string) {
		assert.Equal(t, albumGenre(artist, album, genreName), gorm.ErrRecordNotFound)
	}

	trackGenre := func(artist, album, filename, genreName string) error {
		return m.DB().
			Where("albums.left_path=? AND albums.right_path=? AND tracks.filename=? AND genres.name=?", artist, album, filename, genreName).
			Joins("JOIN tracks ON tracks.id=track_genres.track_id").
			Joins("JOIN genres ON genres.id=track_genres.genre_id").
			Joins("JOIN albums ON albums.id=tracks.album_id").
			Find(&db.TrackGenre{}).
			Error
	}
	isTrackGenre := func(artist, album, filename, genreName string) {
		assert.NoError(t, trackGenre(artist, album, filename, genreName))
	}
	isTrackGenreMissing := func(artist, album, filename, genreName string) {
		assert.Equal(t, trackGenre(artist, album, filename, genreName), gorm.ErrRecordNotFound)
	}

	genre := func(genre string) error {
		return m.DB().Where("name=?", genre).Find(&db.Genre{}).Error
	}
	isGenre := func(genreName string) {
		assert.NoError(t, genre(genreName))
	}
	isGenreMissing := func(genreName string) {
		assert.Equal(t, genre(genreName), gorm.ErrRecordNotFound)
	}

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-a;genre-b") })
	m.SetTrack("artist-0/album-0/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-c;genre-d") })
	m.SetTrack("artist-1/album-2/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-e;genre-f") })
	m.SetTrack("artist-1/album-2/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-g;genre-h") })
	m.ScanAndClean()

	isGenre("genre-a") // genre exists
	isGenre("genre-b") // genre exists
	isGenre("genre-c") // genre exists
	isGenre("genre-d") // genre exists

	isTrackGenre("artist-0/", "album-0", "track-0.flac", "genre-a") // track genre exists
	isTrackGenre("artist-0/", "album-0", "track-0.flac", "genre-b") // track genre exists
	isTrackGenre("artist-0/", "album-0", "track-1.flac", "genre-c") // track genre exists
	isTrackGenre("artist-0/", "album-0", "track-1.flac", "genre-d") // track genre exists
	isTrackGenre("artist-1/", "album-2", "track-0.flac", "genre-e") // track genre exists
	isTrackGenre("artist-1/", "album-2", "track-0.flac", "genre-f") // track genre exists
	isTrackGenre("artist-1/", "album-2", "track-1.flac", "genre-g") // track genre exists
	isTrackGenre("artist-1/", "album-2", "track-1.flac", "genre-h") // track genre exists

	isAlbumGenre("artist-0/", "album-0", "genre-a") // album genre exists
	isAlbumGenre("artist-0/", "album-0", "genre-b") // album genre exists

	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-aa;genre-bb") })
	m.ScanAndClean()

	isTrackGenre("artist-0/", "album-0", "track-0.flac", "genre-aa")       // updated track genre exists
	isTrackGenre("artist-0/", "album-0", "track-0.flac", "genre-bb")       // updated track genre exists
	isTrackGenreMissing("artist-0/", "album-0", "track-0.flac", "genre-a") // old track genre missing
	isTrackGenreMissing("artist-0/", "album-0", "track-0.flac", "genre-b") // old track genre missing

	isAlbumGenreMissing("artist-0/", "album-0", "genre-a") // old album genre missing
	isAlbumGenreMissing("artist-0/", "album-0", "genre-b") // old album genre missing

	isGenreMissing("genre-a") // old genre missing
	isGenreMissing("genre-b") // old genre missing
}

func TestISRCs(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	trackISRC := func(artist, album, filename, isrcVal string) error {
		return m.DB().
			Where("albums.left_path=? AND albums.right_path=? AND tracks.filename=? AND isrc=?", artist, album, filename, isrcVal).
			Joins("JOIN tracks ON tracks.id=track_isrcs.track_id").
			Joins("JOIN albums ON albums.id=tracks.album_id").
			Find(&db.TrackISRC{}).
			Error
	}
	isTrackISRC := func(artist, album, filename, isrcVal string) {
		assert.NoError(t, trackISRC(artist, album, filename, isrcVal))
	}
	isTrackISRCMissing := func(artist, album, filename, isrcVal string) {
		assert.Equal(t, trackISRC(artist, album, filename, isrcVal), gorm.ErrRecordNotFound)
	}

	isrc := func(isrcVal string) error {
		return m.DB().Where("isrc=?", isrcVal).Find(&db.TrackISRC{}).Error
	}
	isISRC := func(isrcVal string) {
		assert.NoError(t, isrc(isrcVal))
	}
	isISRCMissing := func(isrcVal string) {
		assert.Equal(t, isrc(isrcVal), gorm.ErrRecordNotFound)
	}

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789A;123456789B") })
	m.SetTrack("artist-0/album-0/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789C;123456789D") })
	m.SetTrack("artist-1/album-2/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789E;123456789F") })
	m.SetTrack("artist-1/album-2/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789G;123456789H") })
	m.ScanAndClean()

	// irsc value exists
	isISRC("123456789A")
	isISRC("123456789B")
	isISRC("123456789C")
	isISRC("123456789D")

	// track isrc exists
	isTrackISRC("artist-0/", "album-0", "track-0.flac", "123456789A")
	isTrackISRC("artist-0/", "album-0", "track-0.flac", "123456789B")
	isTrackISRC("artist-0/", "album-0", "track-1.flac", "123456789C")
	isTrackISRC("artist-0/", "album-0", "track-1.flac", "123456789D")
	isTrackISRC("artist-1/", "album-2", "track-0.flac", "123456789E")
	isTrackISRC("artist-1/", "album-2", "track-0.flac", "123456789F")
	isTrackISRC("artist-1/", "album-2", "track-1.flac", "123456789G")
	isTrackISRC("artist-1/", "album-2", "track-1.flac", "123456789H")

	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789AA;123456789BB") })
	m.ScanAndClean()

	// updated ISRC exists
	isTrackISRC("artist-0/", "album-0", "track-0.flac", "123456789AA")
	isTrackISRC("artist-0/", "album-0", "track-0.flac", "123456789BB")
	// old track ISRC missing
	isTrackISRCMissing("artist-0/", "album-0", "track-0.flac", "123456789A")
	isTrackISRCMissing("artist-0/", "album-0", "track-0.flac", "123456789B")

	// old ISRC missing
	isISRCMissing("123456789A")
	isISRCMissing("123456789B")
}

func TestISRCSharedByTracks(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789A") })
	m.SetTrack("artist-1/album-2/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.ISRC, "123456789A") })
	m.ScanAndClean()

	var count int
	require.NoError(t, m.DB().Model(db.TrackISRC{}).Where("isrc=?", "123456789A").Count(&count).Error)
	assert.Equal(t, 2, count)
}

func TestMultiFolders(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithDirs(t, []string{"m-1", "m-2", "m-3"})

	m.AddItemsPrefix("m-1")
	m.AddItemsPrefix("m-2")
	m.AddItemsPrefix("m-3")
	m.ScanAndClean()

	var rootDirs []*db.Album
	assert.NoError(t, m.DB().Where("parent_id IS NULL").Find(&rootDirs).Error)
	assert.Equal(t, 3, len(rootDirs))
	for i, r := range rootDirs {
		assert.Equal(t, filepath.Join(m.TmpDir(), fmt.Sprintf("m-%d", i+1)), r.RootDir)
		assert.Equal(t, 0, r.ParentID)
		assert.Equal(t, "", r.LeftPath)
		assert.Equal(t, ".", r.RightPath)
	}

	m.AddCover("m-3/artist-0/album-0/cover.jpg")
	m.ScanAndClean()
	m.LogItems()

	checkCover := func(root string, q string) {
		assert.NoError(t, m.DB().Where(q, filepath.Join(m.TmpDir(), root)).Find(&db.Album{}).Error)
	}

	checkCover("m-1", "root_dir=? AND cover IS NULL")     // mf 1 no cover
	checkCover("m-2", "root_dir=? AND cover IS NULL")     // mf 2 no cover
	checkCover("m-3", "root_dir=? AND cover='cover.jpg'") // mf 3 has cover
}

func TestNewAlbumForExistingArtist(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.ScanAndClean()

	m.LogAlbums()
	m.LogArtists()

	var artist db.Artist
	assert.NoError(t, m.DB().Where("name=?", "artist-2").Find(&artist).Error) // find orig artist
	assert.Greater(t, artist.ID, 0)

	for tr := range 3 {
		m.SetTrack(fmt.Sprintf("artist-2/new-album/track-%d.mp3", tr), func(tags *mockfs.TagInfo) {
			normtag.Set(tags.Tags, normtag.Artist, "artist-2")
			normtag.Set(tags.Tags, normtag.AlbumArtist, "artist-2")
			normtag.Set(tags.Tags, normtag.Album, "new-album")
			normtag.Set(tags.Tags, normtag.Title, fmt.Sprintf("title-%d", tr))
		})
	}

	var updated db.Artist
	assert.NoError(t, m.DB().Where("name=?", "artist-2").Find(&updated).Error) // find updated artist
	assert.Equal(t, updated.ID, artist.ID)                                     // find updated artist

	var all []*db.Artist
	assert.NoError(t, m.DB().Find(&all).Error) // still only 3?
	assert.Equal(t, 3, len(all))               // still only 3?
}

func TestMultiFolderWithSharedArtist(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithDirs(t, []string{"m-0", "m-1"})

	const artistName = "artist-a"

	m.SetTrack(fmt.Sprintf("m-0/%s/album-a/track-1.flac", artistName), func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, artistName)
		normtag.Set(tags.Tags, normtag.AlbumArtist, artistName)
		normtag.Set(tags.Tags, normtag.Album, "album-a")
		normtag.Set(tags.Tags, normtag.Title, "track-1")
	})
	m.ScanAndClean()

	m.SetTrack(fmt.Sprintf("m-1/%s/album-a/track-1.flac", artistName), func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, artistName)
		normtag.Set(tags.Tags, normtag.AlbumArtist, artistName)
		normtag.Set(tags.Tags, normtag.Album, "album-a")
		normtag.Set(tags.Tags, normtag.Title, "track-1")
	})
	m.ScanAndClean()

	var artist db.Artist
	assert.NoError(t, m.DB().Where("name=?", artistName).First(&artist).Error)
	assert.Equal(t, artistName, artist.Name)

	type albumWithCounts struct {
		db.Album
		ChildCount int
		Duration   int
	}

	var artistAlbums []*albumWithCounts
	assert.NoError(t, m.DB().
		Table("albums").
		Select("albums.*, count(sub.id) child_count, sum(sub.length) duration").
		Joins("JOIN album_credits ON album_credits.album_id=albums.id AND album_credits.role='albumartist'").
		Joins("LEFT JOIN tracks sub ON albums.id=sub.album_id").
		Where("album_credits.artist_id=?", artist.ID).
		Group("albums.id").
		Find(&artistAlbums).Error)

	assert.Equal(t, 2, len(artistAlbums))

	for _, album := range artistAlbums {
		assert.Greater(t, album.TagYear, 0)
		assert.Greater(t, album.ChildCount, 0)
		assert.Greater(t, album.Duration, 0)
	}
}

func TestTrackContributors(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.SetTrack("artist-a/album-a/track-1.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Artist, "artist-a")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "artist-a")
		normtag.Set(tags.Tags, normtag.Album, "album-a")
		normtag.Set(tags.Tags, normtag.Title, "track-1")
		normtag.Set(tags.Tags, normtag.Composers, "comp-a", "comp-b")
		normtag.Set(tags.Tags, normtag.Remixer, "rem-a")
		normtag.Set(tags.Tags, "LYRICIST", "lyr-a")
		normtag.Set(tags.Tags, "PRODUCER", "prod-a")
	})
	m.ScanAndClean()

	var track db.Track
	require.NoError(t, m.DB().Preload("Credits.Artist").Where("tag_title=?", "track-1").First(&track).Error)

	type pair struct {
		Role   string
		Artist string
	}
	contributors := func(t *db.Track) []pair {
		var out []pair
		for _, c := range t.Credits {
			if c.Role == db.RoleArtist {
				continue
			}
			out = append(out, pair{Role: c.Role, Artist: c.Artist.Name})
		}
		return out
	}
	assert.ElementsMatch(t, []pair{
		{db.RoleComposer, "comp-a"},
		{db.RoleComposer, "comp-b"},
		{db.RoleRemixer, "rem-a"},
		{db.RoleLyricist, "lyr-a"},
		{db.RoleProducer, "prod-a"},
	}, contributors(&track))

	// contributor artists should also be reachable as track credits on the album's tracks
	for _, name := range []string{"comp-a", "comp-b", "rem-a", "lyr-a", "prod-a"} {
		var count int
		require.NoError(t, m.DB().
			Model(&db.TrackCredit{}).
			Joins("JOIN artists ON artists.id=track_credits.artist_id").
			Where("artists.name=?", name).
			Count(&count).Error)
		assert.Equal(t, 1, count, "expected %q to have a track credit", name)
	}

	// re-scanning with a changed composer list should clear the stale row (comp-b)
	// and add the new one (comp-c). other roles stay since their tags didn't change.
	m.SetTrack("artist-a/album-a/track-1.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Composers, "comp-a", "comp-c")
	})
	m.ScanAndClean()

	require.NoError(t, m.DB().Preload("Credits.Artist").Where("tag_title=?", "track-1").First(&track).Error)
	assert.ElementsMatch(t, []pair{
		{db.RoleComposer, "comp-a"},
		{db.RoleComposer, "comp-c"},
		{db.RoleRemixer, "rem-a"},
		{db.RoleLyricist, "lyr-a"},
		{db.RoleProducer, "prod-a"},
	}, contributors(&track))
}

func TestArtistsCreditedAs(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.SetTrack("vega/mutator/track-1.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Mutator")
		normtag.Set(tags.Tags, normtag.Title, "track-1")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega", "Liz Lamere")
		normtag.Set(tags.Tags, normtag.AlbumArtistsCredit, "Vega", "Lamere")
		normtag.Set(tags.Tags, normtag.Composers, "Liz Lamere", "Alan Vega")
		normtag.Set(tags.Tags, normtag.ComposersCredit, "Lamere", "") // empty credit -> use canonical
	})
	m.ScanAndClean()

	var track db.Track
	require.NoError(t, m.DB().
		Preload("Album.Credits.Artist").
		Preload("Credits.Artist").
		Where("tag_title=?", "track-1").First(&track).Error)

	type pair struct {
		Canonical, Credited string
	}

	var albumArtists []pair
	for _, c := range track.Album.Credits {
		if c.Role != db.RoleAlbumArtist {
			continue
		}
		albumArtists = append(albumArtists, pair{c.Artist.Name, c.CreditedAs})
	}
	assert.ElementsMatch(t, []pair{
		{"Alan Vega", "Vega"},
		{"Liz Lamere", "Lamere"},
	}, albumArtists)

	var contributors []pair
	for _, c := range track.Credits {
		if c.Role == db.RoleArtist {
			continue
		}
		contributors = append(contributors, pair{c.Artist.Name, c.CreditedAs})
	}
	assert.ElementsMatch(t, []pair{
		{"Liz Lamere", "Lamere"},
		{"Alan Vega", ""},
	}, contributors)
}

func TestSymlinkedAlbum(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithDirs(t, []string{"scan"})

	m.AddItemsPrefixWithCovers("temp")

	tempAlbum0 := filepath.Join(m.TmpDir(), "temp", "artist-0", "album-0")
	scanAlbum0 := filepath.Join(m.TmpDir(), "scan", "artist-sym", "album-0")
	m.Symlink(tempAlbum0, scanAlbum0)

	m.ScanAndClean()
	m.LogTracks()
	m.LogAlbums()

	var track db.Track
	require.NoError(t, m.DB().Preload("Album.Parent").Find(&track).Error) // track exists
	require.NotNil(t, track.Album)                                        // track has album
	require.NotZero(t, track.Album.Cover)                                 // album has cover
	require.Equal(t, "artist-sym", track.Album.Parent.RightPath)          // artist is sym

	info, err := os.Stat(track.AbsPath())
	require.NoError(t, err)            // track resolves
	require.False(t, info.IsDir())     // track resolves
	require.NotZero(t, info.ModTime()) // track resolves
}

func TestSymlinkedSubdiscs(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithDirs(t, []string{"scan"})

	addItem := func(prefix, artist, album, disc, track string) {
		p := fmt.Sprintf("%s/%s/%s/%s/%s", prefix, artist, album, disc, track)
		m.SetTrack(p, func(tags *mockfs.TagInfo) {
			normtag.Set(tags.Tags, normtag.Artist, artist)
			normtag.Set(tags.Tags, normtag.AlbumArtist, artist)
			normtag.Set(tags.Tags, normtag.Album, album)
			normtag.Set(tags.Tags, normtag.Title, track)
		})
	}

	addItem("temp", "artist-a", "album-a", "disc-1", "track-1.flac")
	addItem("temp", "artist-a", "album-a", "disc-1", "track-2.flac")
	addItem("temp", "artist-a", "album-a", "disc-1", "track-3.flac")
	addItem("temp", "artist-a", "album-a", "disc-2", "track-1.flac")
	addItem("temp", "artist-a", "album-a", "disc-2", "track-2.flac")
	addItem("temp", "artist-a", "album-a", "disc-2", "track-3.flac")

	tempAlbum0 := filepath.Join(m.TmpDir(), "temp", "artist-a", "album-a")
	scanAlbum0 := filepath.Join(m.TmpDir(), "scan", "artist-a", "album-sym")
	m.Symlink(tempAlbum0, scanAlbum0)

	m.ScanAndClean()
	m.LogTracks()
	m.LogAlbums()

	var track db.Track
	assert.NoError(t, m.DB().Preload("Album.Parent").Find(&track).Error) // track exists
	assert.NotNil(t, track.Album)                                        // track has album
	assert.Equal(t, "album-sym", track.Album.Parent.RightPath)           // artist is sym

	info, err := os.Stat(track.AbsPath())
	assert.NoError(t, err)            // track resolves
	assert.False(t, info.IsDir())     // track resolves
	assert.NotZero(t, info.ModTime()) // track resolves
}

func TestSymlinkEscapesMusicDirs(t *testing.T) {
	t.Parallel()
	m := mockfs.NewWithDirs(t, []string{"scandir"})

	require.NoError(t, os.MkdirAll(filepath.Join(m.TmpDir(), "otherdir", "artist", "album-test"), os.ModePerm))
	require.NoError(t, os.Symlink(
		filepath.Join(m.TmpDir(), "otherdir", "artist"),
		filepath.Join(m.TmpDir(), "scandir", "artist"),
	))

	m.ScanAndClean()

	var albums []*db.Album
	require.NoError(t, m.DB().Find(&albums).Error)
	require.Len(t, albums, 3)
}

func TestTagErrors(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItemsWithCovers()
	m.SetTrack("artist-1/album-0/track-0.flac", func(tags *mockfs.TagInfo) {
		tags.Error = scanner.ErrReadingTags
	})
	m.SetTrack("artist-1/album-1/track-0.flac", func(tags *mockfs.TagInfo) {
		tags.Error = scanner.ErrReadingTags
	})

	st, err := m.ScanAndCleanErr()
	errs, ok := err.(interface{ Unwrap() []error })
	assert.True(t, ok)

	assert.ErrorAs(t, err, &errs)
	assert.ErrorIs(t, err, scanner.ErrReadingTags)
	assert.Equal(t, 2, len(errs.Unwrap()))               // we have 2 track errors
	assert.Equal(t, m.NumTracks()-2, st.SeenTracks())    // we saw all tracks bar the 2 broken ones
	assert.Equal(t, m.NumTracks()-2, st.SeenTracksNew()) // we have all tracks bar the 2 broken ones

	// album metadata falls back to the first readable track
	var album db.Album
	require.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-1/", "album-0").Find(&album).Error)
	assert.Equal(t, "album-0", album.TagTitle)
	assert.Equal(t, "artist-1", album.TagAlbumArtist)

	st, err = m.ScanAndCleanErr()
	errs, ok = err.(interface{ Unwrap() []error })
	assert.True(t, ok)

	assert.Equal(t, 2, len(errs.Unwrap()))            // we have 2 track errors
	assert.Equal(t, m.NumTracks()-2, st.SeenTracks()) // we saw all tracks bar the 2 broken ones
	assert.Equal(t, 0, st.SeenTracksNew())            // we have no new tracks
}

// https://github.com/sentriz/gonic/issues/185#issuecomment-1050092128
func TestCompilationAlbumWithoutAlbumArtist(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	const pathArtist = "various-artists"
	const pathAlbum = "my-compilation"
	const toAdd = 5

	// add tracks to one folder with random artists and no album artist tag
	for i := range toAdd {
		p := fmt.Sprintf("%s/%s/track-%d.flac", pathArtist, pathAlbum, i)
		m.SetTrack(p, func(tags *mockfs.TagInfo) {
			// don't set an album artist
			normtag.Set(tags.Tags, normtag.Title, fmt.Sprintf("track %d", i))
			normtag.Set(tags.Tags, normtag.Artist, fmt.Sprintf("artist %d", i))
			normtag.Set(tags.Tags, normtag.Album, pathArtist)
		})
	}

	m.ScanAndClean()

	var trackCount int
	assert.NoError(t, m.DB().Model(&db.Track{}).Count(&trackCount).Error)
	assert.Equal(t, 5, trackCount)

	var artists []*db.Artist
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Group("artists.id").Find(&artists).Error)
	assert.Equal(t, 1, len(artists))             // we only have one album artist
	assert.Equal(t, "artist 0", artists[0].Name) // it came from the first track's fallback to artist tag

	var artistAlbums []*db.Album
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.album_id=albums.id AND album_credits.role='albumartist'").Where("album_credits.artist_id=?", artists[0].ID).Find(&artistAlbums).Error)
	assert.Equal(t, 1, len(artistAlbums)) // the artist has one album
	assert.Equal(t, pathAlbum, artistAlbums[0].RightPath)
	assert.Equal(t, pathArtist+"/", artistAlbums[0].LeftPath)
}

func TestIncrementalScanNoChangeNoUpdatedAt(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()

	m.ScanAndClean()
	var albumsA []db.Album
	require.NoError(t, m.DB().Order("id").Find(&albumsA).Error)

	m.ScanAndClean()
	var albumsB []db.Album
	require.NoError(t, m.DB().Order("id").Find(&albumsB).Error)

	require.Len(t, albumsB, len(albumsA))
	for i, album := range albumsA {
		assert.Equal(t, album.UpdatedAt, albumsB[i].UpdatedAt, "album %d", album.ID)
	}
}

// https://github.com/sentriz/gonic/issues/230
func TestAlbumAndArtistSameNameWeirdness(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	const name = "same"

	add := func(path string, a ...any) {
		m.SetTrack(fmt.Sprintf(path, a...), func(tags *mockfs.TagInfo) {})
	}

	add("an-artist/%s/track-1.flac", name)
	add("an-artist/%s/track-2.flac", name)
	add("%s/an-album/track-1.flac", name)
	add("%s/an-album/track-2.flac", name)

	m.ScanAndClean()

	var albums []*db.Album
	assert.NoError(t, m.DB().Find(&albums).Error)
	assert.Equal(t, len(albums), 5) // root, 2 artists, 2 albums
}

func TestNoOrphanedGenres(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-a;genre-b") })
	m.SetTrack("artist-0/album-0/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-c;genre-d") })
	m.SetTrack("artist-1/album-2/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-e;genre-f") })
	m.SetTrack("artist-1/album-2/track-1.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-g;genre-h") })
	m.ScanAndClean()

	m.RemoveAll("artist-0")
	m.RemoveAll("artist-1")
	m.RemoveAll("artist-2")
	m.ScanAndClean()

	var genreCount int
	assert.NoError(t, m.DB().Model(&db.Genre{}).Count(&genreCount).Error)
	assert.Equal(t, 0, genreCount)
}

// https://github.com/sentriz/gonic/issues/466
func TestNoOrphanedGenresButOnlyDeleteTracks(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { normtag.Set(tags.Tags, normtag.Genre, "genre-a") })
	m.ScanAndClean()

	trackPaths, err := filepath.Glob(filepath.Join(m.TmpDir(), "*", "*", "*.flac"))
	assert.NoError(t, err)

	for _, path := range trackPaths {
		assert.NoError(t, os.Remove(path))
	}

	m.ScanAndClean()

	var tracks []*db.Track
	assert.NoError(t, m.DB().Find(&tracks).Error)
	assert.Len(t, tracks, 0)

	var genres []*db.Genre
	assert.NoError(t, m.DB().Find(&genres).Error)
	assert.Len(t, genres, 0)

	var trackGenres []*db.TrackGenre
	assert.NoError(t, m.DB().Find(&trackGenres).Error)
	assert.Len(t, trackGenres, 0)

	var albumGenres []*db.AlbumGenre
	assert.NoError(t, m.DB().Find(&albumGenres).Error)
	assert.Len(t, albumGenres, 0)
}

func TestMultiArtistSupport(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItemsGlob("artist-0/album-[012]/track-0.*")
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Mutator")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega", "Liz Lamere")
	})
	m.SetTrack("artist-0/album-1/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Dead Man")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega", "Mercury Rev")
	})
	m.SetTrack("artist-0/album-2/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Yerself Is Steam")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "Mercury Rev")
	})

	m.ScanAndClean()

	var artists []*db.Artist
	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Group("artists.id").Find(&artists).Error)
	assert.Len(t, artists, 3) // alan, liz, mercury

	var albumArtists []*db.AlbumCredit
	assert.NoError(t, m.DB().Where("role=?", db.RoleAlbumArtist).Find(&albumArtists).Error)
	assert.Len(t, albumArtists, 5)

	type row struct{ Artist, Albums string }
	state := func() []row {
		var table []row
		assert.NoError(t, m.DB().
			Select("artists.name artist, group_concat(albums.tag_title, ';') albums").
			Model(db.Artist{}).
			Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").
			Joins("JOIN albums ON albums.id=album_credits.album_id").
			Order("artists.name, albums.tag_title").
			Group("artists.id").
			Scan(&table).
			Error)

		return table
	}

	assert.Equal(t,
		[]row{
			{"Alan Vega", "Mutator;Dead Man"},
			{"Liz Lamere", "Mutator"},
			{"Mercury Rev", "Dead Man;Yerself Is Steam"},
		},
		state())

	m.RemoveAll("artist-0/album-2")
	m.SetTrack("artist-0/album-1/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Dead Man")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega")
	})

	m.ScanAndClean()

	assert.NoError(t, m.DB().Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role='albumartist'").Group("artists.id").Find(&artists).Error)
	assert.Len(t, artists, 2) // alan, liz

	assert.NoError(t, m.DB().Where("role=?", db.RoleAlbumArtist).Find(&albumArtists).Error)
	assert.Len(t, albumArtists, 3)

	assert.Equal(t,
		[]row{
			{"Alan Vega", "Mutator;Dead Man"},
			{"Liz Lamere", "Mutator"},
		},
		state())
}

func TestMultiArtistPreload(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItemsGlob("artist-0/album-[012]/track-0.*")
	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Mutator")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega", "Liz Lamere")
	})
	m.SetTrack("artist-0/album-1/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Dead Man")
		normtag.Set(tags.Tags, normtag.AlbumArtists, "Alan Vega", "Mercury Rev")
	})
	m.SetTrack("artist-0/album-2/track-0.flac", func(tags *mockfs.TagInfo) {
		normtag.Set(tags.Tags, normtag.Album, "Yerself Is Steam")
		normtag.Set(tags.Tags, normtag.AlbumArtist, "Mercury Rev")
	})

	m.ScanAndClean()

	var albums []*db.Album
	assert.NoError(t, m.DB().Preload("Credits.Artist").Find(&albums).Error)
	assert.GreaterOrEqual(t, len(albums), 3)

	for _, album := range albums {
		switch album.TagTitle {
		case "Mutator":
			assert.Len(t, album.Credits, 2)
		case "Dead Man":
			assert.Len(t, album.Credits, 2)
		case "Yerself Is Steam":
			assert.Len(t, album.Credits, 1)
		}
	}

	var artists []*db.Artist
	assert.NoError(t, m.DB().
		Joins("JOIN album_credits ON album_credits.artist_id=artists.id AND album_credits.role=?", db.RoleAlbumArtist).
		Group("artists.id").Find(&artists).Error)
	assert.Equal(t, 3, len(artists))

	albumsForArtist := func(artistID int) int {
		var count int
		assert.NoError(t, m.DB().
			Model(&db.AlbumCredit{}).
			Where("artist_id=? AND role=?", artistID, db.RoleAlbumArtist).
			Count(&count).Error)
		return count
	}
	for _, artist := range artists {
		switch artist.Name {
		case "Alan Vega":
			assert.Equal(t, 2, albumsForArtist(artist.ID))
		case "Mercury Rev":
			assert.Equal(t, 2, albumsForArtist(artist.ID))
		case "Liz Lamere":
			assert.Equal(t, 1, albumsForArtist(artist.ID))
		}
	}
}

// https://github.com/sentriz/gonic/issues/402
func TestRootNoClobberOnError(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)

	m.AddItems()

	m.SetTrack("artist-0/album-0/track-0.flac", func(tags *mockfs.TagInfo) { tags.Error = fmt.Errorf("no") }) // give a track an error
	m.AddCover("artist-0/album-0/Artwork/cover.png")                                                          // and add an extra cover dir

	_, err := m.ScanAndCleanErr()
	require.Error(t, err)

	var roots []*db.Album
	require.NoError(t, m.DB().Find(&roots, "parent_id IS NULL").Error)
	require.Len(t, roots, 1)
	require.Equal(t, ".", roots[0].RightPath)
	require.Equal(t, 0, roots[0].ParentID)
}

// https://github.com/sentriz/gonic/issues/437
func TestPrefixOverlap(t *testing.T) {
	t.Parallel()

	m := mockfs.NewWithDirs(t, []string{
		"/music/tagged",
		"/music/taggedmanual",
	})

	m.AddItemsPrefix("/music/tagged")
	m.AddItemsPrefix("/music/taggedmanual")

	m.ScanAndClean()

	var taggedManual int
	require.NoError(t, m.DB().Model(db.Album{}).Where("root_dir LIKE ?", `%/taggedmanual`).Count(&taggedManual).Error)
	require.Greater(t, taggedManual, 1)

	var tagged int
	require.NoError(t, m.DB().Model(db.Album{}).Where("root_dir LIKE ?", `%/tagged`).Count(&tagged).Error)
	require.Greater(t, tagged, 1)
}

// https://github.com/sentriz/gonic/pull/448
func TestReadDoubleDelim(t *testing.T) {
	t.Parallel()

	spec := &tags.Spec{Sources: []tags.Source{{Key: "X"}}}
	trags := tags.Tags{"X": {`DON'T//BE//⚜⚜⚜`}}
	setting := tags.MultiValueSetting{Mode: tags.Delim, Delim: `/`}

	values := tags.ReadValues(trags, spec, setting)
	require.Equal(t, []string{`DON'T`, ``, `BE`, ``, `⚜⚜⚜`}, values)
}

// https://github.com/sentriz/gonic/issues/693
func TestCreatedAtMatchesFileTime(t *testing.T) {
	t.Parallel()
	m := mockfs.New(t)
	m.AddItems()

	// sleep so any "now" timestamp captured during the scan is clearly distinguishable
	// from the timestamps of the files we just created
	time.Sleep(200 * time.Millisecond)

	beforeScan := time.Now()
	m.ScanAndClean()

	t.Run("track", func(t *testing.T) {
		t.Parallel()
		var track db.Track
		require.NoError(t, m.DB().Where("filename=?", "track-0.flac").Find(&track, "album_id IN (SELECT id FROM albums WHERE right_path='album-0')").Error)
		require.True(t, track.CreatedAt.Before(beforeScan), "track.CreatedAt %v should predate scan start %v (it should be the file's birth/mod time, not the scan time)", track.CreatedAt, beforeScan)
	})

	t.Run("album", func(t *testing.T) {
		t.Parallel()
		var album db.Album
		require.NoError(t, m.DB().Where("left_path=? AND right_path=?", "artist-0/", "album-0").Find(&album).Error)
		require.True(t, album.CreatedAt.Before(beforeScan), "album.CreatedAt %v should predate scan start %v (it should be the file's birth/mod time, not the scan time)", album.CreatedAt, beforeScan)
	})
}

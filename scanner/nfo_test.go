package scanner

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadArtistThumb(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	musicDir := filepath.Join(root, "music")
	dir := filepath.Join(musicDir, "album")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	imagePath := filepath.Join(dir, "photo #100%.jpg")
	require.NoError(t, os.WriteFile(imagePath, nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "outside.jpg"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(musicDir, "outside.jpg"), nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(musicDir, "outside.jpg"), filepath.Join(dir, "outside-link.jpg")))
	u := url.URL{Scheme: "file", Path: imagePath}
	id := "<musicbrainzartistid>artist-id</musicbrainzartistid>"
	multipleIDs := id + "<musicbrainzartistid>other-id</musicbrainzartistid>"
	thumb := "<artistthumb><relativepath>photo #100%.jpg</relativepath></artistthumb>"

	for _, tc := range []struct {
		name string
		doc  string
		mbid string
		err  string
	}{
		{"wrapped", `<root xmlns="NFOStandard"><media><album>` + id + thumb + "</album></media></root>", "artist-id", ""},
		{"standalone", "<album>" + id + thumb + "</album>", "artist-id", ""},
		{"file URL", "<album>" + id + "<artistthumb><url>" + u.String() + "</url></artistthumb></album>", "artist-id", ""},
		{"album artist ID", "<album>" + id + "<musicbrainzalbumartistid>other-id</musicbrainzalbumartistid>" + thumb + "</album>", "other-id", ""},
		{"missing ID", "<album>" + thumb + "</album>", "", ""},
		{"remote URL", "<album>" + id + "<artistthumb><url>https://example.invalid/photo.jpg</url></artistthumb></album>", "", ""},
		{"multiple IDs", "<album>" + multipleIDs + thumb + "</album>", "", "multiple MusicBrainz"},
		{"multiple IDs without thumb", "<album>" + multipleIDs + "</album>", "", ""},
		{"multiple IDs with empty thumb", "<album>" + multipleIDs + "<artistthumb> </artistthumb></album>", "", ""},
		{"multiple IDs with remote thumb", "<album>" + multipleIDs + "<artistthumb><url>https://example.invalid/photo.jpg</url></artistthumb></album>", "", ""},
		{"outside library", "<album>" + id + "<artistthumb>../../outside.jpg</artistthumb></album>", "", "path escapes base"},
		{"outside album", "<album>" + id + "<artistthumb>../outside.jpg</artistthumb></album>", "", "path escapes base"},
		{"symlink outside album", "<album>" + id + "<artistthumb>outside-link.jpg</artistthumb></album>", "", "path escapes base"},
		{"missing image", "<album>" + id + "<artistthumb>missing.jpg</artistthumb></album>", "", "resolve artwork"},
		{"malformed XML", "<album><artistthumb>", "", "XML"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "album.nfo")
			require.NoError(t, os.WriteFile(path, []byte(tc.doc), 0o600))
			mbid, got, err := readArtistThumb(path, dir)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.mbid, mbid)
			if tc.mbid != "" {
				require.Equal(t, imagePath, got)
			} else {
				require.Empty(t, got)
			}
		})
	}
}

func TestReadArtistThumbLibraryPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	musicDir := filepath.Join(root, "music")
	dir := filepath.Join(musicDir, "album")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	imagePath := filepath.Join(musicDir, "folder.jpg")
	outsidePath := filepath.Join(root, "outside.jpg")
	require.NoError(t, os.WriteFile(imagePath, nil, 0o600))
	require.NoError(t, os.WriteFile(outsidePath, nil, 0o600))
	require.NoError(t, os.Symlink(imagePath, filepath.Join(dir, "inside-link.jpg")))
	require.NoError(t, os.Symlink(outsidePath, filepath.Join(dir, "outside-link.jpg")))
	u := url.URL{Scheme: "file", Path: imagePath}

	for _, tc := range []struct {
		name  string
		thumb string
		err   string
	}{
		{"parent image", "<relativepath>../folder.jpg</relativepath>", ""},
		{"absolute path", "<url>" + imagePath + "</url>", ""},
		{"file URL", "<url>" + u.String() + "</url>", ""},
		{"symlink within library", "<relativepath>inside-link.jpg</relativepath>", ""},
		{"outside library", "<relativepath>../../outside.jpg</relativepath>", "path escapes base"},
		{"symlink outside library", "<relativepath>outside-link.jpg</relativepath>", "path escapes base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "album.nfo")
			doc := "<album><musicbrainzartistid>artist-id</musicbrainzartistid><artistthumb>" + tc.thumb + "</artistthumb></album>"
			require.NoError(t, os.WriteFile(path, []byte(doc), 0o600))
			mbid, got, err := readArtistThumb(path, musicDir)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				require.Empty(t, mbid)
				require.Empty(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "artist-id", mbid)
			require.Equal(t, imagePath, got)
		})
	}
}

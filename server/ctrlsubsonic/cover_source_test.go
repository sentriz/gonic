package ctrlsubsonic

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"go.senan.xyz/gonic/cache"
	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
)

func TestCoverSourceSet(t *testing.T) {
	t.Parallel()

	cs := CoverSourceAuto
	require.NoError(t, cs.Set("prefer-tag"))
	require.Equal(t, CoverSourcePreferTag, cs)

	require.Error(t, cs.Set("tags"))
	require.Equal(t, CoverSourcePreferTag, cs)
}

func TestCoverSourceResolve(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	// the album's embedded cover comes from its first track, so request the second
	var track db.Track
	require.NoError(t, f.dbc.Where("album_id=? AND id<>?", f.albumVA.ID, f.trackVA0.ID).First(&track).Error)

	file, albumTag, trackTag := *f.albumVA.SID(), *f.trackVA0.SID(), *track.SID()
	none := specid.ID{}

	type expected struct{ album, track specid.ID }

	for _, tc := range []struct {
		name                     string
		file, albumTag, trackTag bool
		expected                 map[CoverSource]expected
	}{
		{"all", true, true, true, map[CoverSource]expected{
			CoverSourceAuto:       {file, trackTag},
			CoverSourcePreferFile: {file, file},
			CoverSourcePreferTag:  {albumTag, trackTag},
			CoverSourceFile:       {file, file},
			CoverSourceTag:        {albumTag, trackTag},
		}},
		{"file and album tag", true, true, false, map[CoverSource]expected{
			CoverSourceAuto:       {file, file},
			CoverSourcePreferFile: {file, file},
			CoverSourcePreferTag:  {albumTag, albumTag},
			CoverSourceFile:       {file, file},
			CoverSourceTag:        {albumTag, albumTag},
		}},
		{"file and track tag", true, false, true, map[CoverSource]expected{
			CoverSourceAuto:       {file, trackTag},
			CoverSourcePreferFile: {file, file},
			CoverSourcePreferTag:  {file, trackTag},
			CoverSourceFile:       {file, file},
			CoverSourceTag:        {none, trackTag},
		}},
		{"tags", false, true, true, map[CoverSource]expected{
			CoverSourceAuto:       {albumTag, trackTag},
			CoverSourcePreferFile: {albumTag, trackTag},
			CoverSourcePreferTag:  {albumTag, trackTag},
			CoverSourceFile:       {none, none},
			CoverSourceTag:        {albumTag, trackTag},
		}},
		{"file", true, false, false, map[CoverSource]expected{
			CoverSourceAuto:       {file, file},
			CoverSourcePreferFile: {file, file},
			CoverSourcePreferTag:  {file, file},
			CoverSourceFile:       {file, file},
			CoverSourceTag:        {none, none},
		}},
	} {
		f.albumVA.Cover = ""
		if tc.file {
			f.albumVA.Cover = "cover.png"
		}
		f.albumVA.EmbeddedCoverTrackID = nil
		if tc.albumTag {
			f.albumVA.EmbeddedCoverTrackID = &f.trackVA0.ID
		}
		track.HasEmbeddedCover = tc.trackTag
		require.NoError(t, f.dbc.Save(&f.albumVA).Error)
		require.NoError(t, f.dbc.Save(&track).Error)

		for cs, exp := range tc.expected {
			for id, expID := range map[specid.ID]specid.ID{*f.albumVA.SID(): exp.album, *track.SID(): exp.track} {
				coverID, err := cs.resolve(f.dbc, id)
				require.Equal(t, expID, coverID, "%s: %s: %s", tc.name, cs, id)
				if expID == none {
					require.ErrorIs(t, err, errCoverEmpty)
					continue
				}
				require.NoError(t, err)
			}
		}
	}
}

func TestGetCoverArtCoverSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.contr.coverCache = cache.New(t.TempDir(), 10)

	fileColor, tagColor := color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}
	f.contr.tagReader = coverReader{cover: encodeCover(t, tagColor)}

	f.albumVA.Cover = "cover.png"
	require.NoError(t, f.dbc.Save(&f.albumVA).Error)
	coverPath := filepath.Join(f.m.TmpDir(), "m-1", "various", "comp", f.albumVA.Cover)
	require.NoError(t, os.WriteFile(coverPath, encodeCover(t, fileColor), 0o600))

	// the cache is shared, so a changed source must not serve a cover cached for the previous one
	for _, cs := range []CoverSource{CoverSourceFile, CoverSourceTag, CoverSourceFile} {
		f.contr.coverSource = cs

		w, r := makeHTTPMock(url.Values{"id": {f.albumVA.SID().String()}}, f.admin)
		require.Nil(t, f.contr.ServeGetCoverArt(w, r))
		img, _, err := image.Decode(w.Body)
		require.NoError(t, err)

		red, green, _, _ := img.At(0, 0).RGBA()
		require.Equal(t, cs == CoverSourceTag, green > red, cs)
	}
}

type coverReader struct {
	propsReader
	cover []byte
}

func (r coverReader) ReadCover(string) ([]byte, error) { return r.cover, nil }

func encodeCover(tb testing.TB, c color.Color) []byte {
	tb.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, c)
	var buf bytes.Buffer
	require.NoError(tb, png.Encode(&buf, img))
	return buf.Bytes()
}

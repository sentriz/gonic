package ctrlsubsonic

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/scanner"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
	"go.senan.xyz/gonic/tags/ffprobe"
)

func TestLyricsTranslationLanguage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		want string
	}{
		{"Song [live].pt-BR.lrc", "pt-BR"},
		{"Song [live].zh-Hant.lrc", "zh-Hant"},
		{"Song [live].ja.lrc", "ja"},
		{"Song [live].fra.lrc", "fr"},
		{"Song [live].pt-br.lrc", "pt-BR"},
		{"Song [live].lrc", ""},
		{"Song [live].live.lrc", ""},
		{"Song [live].pt-BR.lrc.bak", ""},
		{"Song [live].pt_BR.lrc", ""},
		{"Song [live].und.lrc", ""},
		{"Song [live].und-BR.lrc", ""},
		{"Song [live].xxx-BR.lrc", ""},
		{"Other.pt-BR.lrc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := lyricsTranslationLanguage("Song [live]", tc.name)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.want != "", ok)
		})
	}
}

func TestLyricsAllEnhanced(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0600))
	}
	write("Song [live].lrc", "[00:01.25]Hello\n[00:03.50]World\n")
	write("Song [live].pt-BR.lrc", "\ufeff[00:01.25]Ol\u00e1\n[00:03.50]Mundo\n")
	write("Song [live].fr.lrc", "[00:01.25]Bonjour\n")
	write("Song [live].fra.lrc", "[00:01.25]Duplicate\n")
	write("Song [live].fr.jpg", "")
	write("Song [live].en.lrc", "[00:01.25]Another track\n")
	write("Song [live].en.MP3", "")
	write("Song [live].ru.lrc", "")
	write("Song [live].zh.lrc", "[00:01.25]  \n")
	write("Other.ja.lrc", "[00:01.25]Other\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "Song [live].ja.lrc"), 0700))

	c := Controller{tagReader: ffprobe.Reader{}}
	track := db.Track{Filename: "Song [live].flac", Album: &db.Album{RootDir: dir}}
	legacy, err := c.lyricsAll(track, false)
	require.NoError(t, err)
	require.Len(t, legacy, 1)
	require.Empty(t, legacy[0].Kind)

	got, err := c.lyricsAll(track, true)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, "main", got[0].Kind)
	require.Equal(t, legacy[0].Lines, got[0].Lines)
	require.Equal(t, "fr", got[1].Lang)
	require.Equal(t, "translation", got[1].Kind)
	require.Equal(t, "Bonjour", got[1].Lines[0].Value)
	require.Equal(t, "pt-BR", got[2].Lang)
	require.Equal(t, "translation", got[2].Kind)
	require.True(t, got[2].Synced)

	start1, start2 := int64(1250), int64(3500)
	require.Equal(t, []spec.Lyric{
		{Start: &start1, Value: "Ol\u00e1"},
		{Start: &start2, Value: "Mundo"},
	}, got[2].Lines)

	require.NoError(t, os.Remove(filepath.Join(dir, "Song [live].lrc")))
	got, err = c.lyricsAll(track, true)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)
}

func TestLyricsAllEmptyMain(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Song.lrc"), []byte("[00:01.25]  \n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Song.txt"), []byte(" \n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Song.pt-BR.lrc"), []byte("[00:01.25]Ola\n"), 0o600))

	c := Controller{tagReader: ffprobe.Reader{}}
	track := db.Track{Filename: "Song.flac", Album: &db.Album{RootDir: dir}, TagLyrics: " \n"}
	legacy, err := c.lyricsAll(track, false)
	require.NoError(t, err)
	require.Len(t, legacy, 3)

	got, err := c.lyricsAll(track, true)
	require.NoError(t, err)
	require.Len(t, got, len(legacy))
	for i, lyrics := range got {
		require.Equal(t, "main", lyrics.Kind)
		require.Equal(t, legacy[i].Lines, lyrics.Lines)
	}
}

func TestGetLyricsBySongIDEnhanced(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.contr.tagReader = ffprobe.Reader{}

	// Use an embedded original and an external translation, without a main LRC.
	track := f.trackVA0
	track.Album = &f.albumVA
	require.NoError(t, f.dbc.Model(&db.Track{}).Where("id=?", track.ID).
		Update("tag_lyrics", "[00:01.25]Hello\n").Error)
	path := track.AbsPath()
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	require.NoError(t, os.WriteFile(stem+".pt-BR.lrc", []byte("[00:01.25]Ola\n"), 0o600))

	for _, tc := range []struct {
		name     string
		enhanced string
		want     int
	}{
		{"default", "", 1},
		{"disabled", "false", 1},
		{"enabled", "true", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q := url.Values{"id": {track.SID().String()}}
			if tc.enhanced != "" {
				q.Set("enhanced", tc.enhanced)
			}
			body := f.query(t, f.contr.ServeGetLyricsBySongID, f.admin, q)
			var sub spec.SubsonicResponse
			require.NoError(t, json.Unmarshal([]byte(body), &sub))
			require.Equal(t, "ok", sub.Response.Status)
			require.NotNil(t, sub.Response.LyricsList)
			lyrics := sub.Response.LyricsList.StructuredLyrics
			require.Len(t, lyrics, tc.want)
			start := int64(1250)
			require.Equal(t, []spec.Lyric{{Start: &start, Value: "Hello"}}, lyrics[0].Lines)
			if tc.enhanced != "true" {
				require.NotContains(t, body, `"kind"`)
				return
			}
			require.Equal(t, "main", lyrics[0].Kind)
			require.Equal(t, "translation", lyrics[1].Kind)
			require.Equal(t, "pt-BR", lyrics[1].Lang)
			require.True(t, lyrics[1].Synced)
			require.Equal(t, []spec.Lyric{{Start: &start, Value: "Ola"}}, lyrics[1].Lines)
		})
	}

	body := f.query(t, f.contr.ServeGetOpenSubsonicExtensions, f.admin, url.Values{})
	var sub spec.SubsonicResponse
	require.NoError(t, json.Unmarshal([]byte(body), &sub))
	require.NotNil(t, sub.Response.OpenSubsonicExtensions)
	require.Contains(t, *sub.Response.OpenSubsonicExtensions, spec.OpenSubsonicExtension{Name: "songLyrics", Versions: []int{1, 2}})

	body = f.query(t, f.contr.ServeGetLyrics, f.admin, url.Values{
		"artist":   {track.TagTrackArtist},
		"title":    {track.TagTitle},
		"enhanced": {"true"},
	})
	sub = spec.SubsonicResponse{}
	require.NoError(t, json.Unmarshal([]byte(body), &sub))
	require.Equal(t, "ok", sub.Response.Status)
	require.NotNil(t, sub.Response.Lyrics)
	require.Equal(t, "Hello", sub.Response.Lyrics.Value)
}

func TestLyricsKindSerialization(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"", "main", "translation"} {
		entry := spec.StructuredLyrics{Lang: "pt-BR", Kind: kind}
		j, err := json.Marshal(entry)
		require.NoError(t, err)
		x, err := xml.Marshal(entry)
		require.NoError(t, err)
		if kind == "" {
			require.NotContains(t, string(j), `"kind"`)
			require.NotContains(t, string(x), `kind=`)
		} else {
			require.Contains(t, string(j), `"kind":"`+kind+`"`)
			require.Contains(t, string(x), `kind="`+kind+`"`)
		}
	}
}

func TestValidUUID(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		value string
		valid bool
	}{
		{value: "00000000-0000-0000-0000-0000000000ab", valid: true},
		{value: "000000000000000000000000000000ab", valid: true},
		{value: "{00000000-0000-0000-0000-0000000000ab}", valid: true},
		{value: "urn:uuid:00000000-0000-0000-0000-0000000000ab", valid: true},
		{value: "00000000-0000-0000-0000-0000000000ag", valid: false},
		{value: "000000000000000000000000000000ag", valid: false},
		{value: "[00000000-0000-0000-0000-0000000000ab]", valid: false},
		{value: "not-a-uuid", valid: false},
	} {
		require.Equal(t, tc.valid, validUUID(tc.value), tc.value)
	}
}

func TestBuildFuzzy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		query string
		want  string
	}{
		// plain substring search — unchanged behaviour
		{"album", "%album%"},
		{"artist", "%artist%"},
		{"track", "%track%"},
		// multi-word collapses spaces into % separators
		{"foo bar", "%foo%bar%"},
		// trailing * → prefix wildcard (iSub and similar clients)
		{"Abigail*", "abigail%"},
		{"album*", "album%"},
		{"artist*", "artist%"},
		// multi-word with trailing * — words joined, then prefix
		{"foo bar*", "foo%bar%"},
		// bare * is an empty prefix (matches everything)
		{"*", "%"},
		// no * in the middle — treated as literal (substring match)
		{"al*bum", "%al*bum%"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, buildFuzzy(tt.query))
		})
	}
}

func TestGetNowPlaying(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seq = true

	// fixture plays are from 2020, all outside the one hour window
	f.run(t, f.contr.ServeGetNowPlaying, f.admin,
		query{url.Values{}, "empty", false},
	)

	alt2 := &db.User{Name: "alt2"}
	require.NoError(t, f.dbc.Where("name=?", "alt2").First(alt2).Error)

	// scrobble tracks admin never played, so the golden file has no admin
	// "played" timestamps stamped with time.Now()
	f.query(t, f.contr.ServeScrobble, f.alt, url.Values{
		"id":   {f.trackVA0.SID().String()},
		"time": {fmt.Sprint(time.Now().Add(-20 * time.Minute).UnixMilli())},
	})
	f.query(t, f.contr.ServeScrobble, f.alt, url.Values{
		"id":   {f.trackAB1.SID().String()},
		"time": {fmt.Sprint(time.Now().Add(-10 * time.Minute).UnixMilli())},
	})

	// replaying a track updates its existing play, which has a lower id than the track after it
	f.query(t, f.contr.ServeScrobble, f.alt, url.Values{
		"id":   {f.trackVA0.SID().String()},
		"time": {fmt.Sprint(time.Now().Add(-5 * time.Minute).UnixMilli())},
	})
	f.query(t, f.contr.ServeScrobble, alt2, url.Values{
		"id":   {f.trackAB1.SID().String()},
		"time": {fmt.Sprint(time.Now().Add(-30 * time.Minute).UnixMilli())},
	})

	f.run(t, f.contr.ServeGetNowPlaying, f.admin,
		query{url.Values{}, "recent_plays", false},
	)
}

func TestStartScan(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		admin        bool
		scanNonAdmin bool
		wantAllowed  bool
	}{
		{"admin", true, false, true},
		{"non admin", false, false, false},
		{"non admin enabled", false, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.contr.scanNonAdmin = tt.scanNonAdmin
			f.contr.scanner = scanner.New(nil, f.dbc, nil, nil, "", false, nil)
			require.True(t, f.contr.scanner.StartScanning())

			user := f.alt
			if tt.admin {
				user = f.admin
			}
			body := f.query(t, f.contr.ServeStartScan, user, url.Values{})
			var sub spec.SubsonicResponse
			require.NoError(t, json.Unmarshal([]byte(body), &sub))

			if !tt.wantAllowed {
				require.Equal(t, "failed", sub.Response.Status)
				require.NotNil(t, sub.Response.Error)
				require.Equal(t, 50, sub.Response.Error.Code)
				return
			}
			require.Equal(t, "ok", sub.Response.Status)
			require.NotNil(t, sub.Response.ScanStatus)
			require.True(t, sub.Response.ScanStatus.Scanning)
		})
	}
}

func TestScrobbleNowPlayingNotCounted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	f.query(t, f.contr.ServeScrobble, f.alt, url.Values{
		"id":         {f.trackVA0.SID().String()},
		"submission": {"false"},
	})
	f.query(t, f.contr.ServeScrobble, f.alt, url.Values{
		"id": {f.trackVA0.SID().String()},
	})

	var play db.TrackPlay
	require.NoError(t, f.dbc.Where("user_id=? AND track_id=?", f.alt.ID, f.trackVA0.ID).First(&play).Error)
	require.Equal(t, 1.0, play.Count)
	require.Equal(t, f.trackVA0.Length, play.Length)
}

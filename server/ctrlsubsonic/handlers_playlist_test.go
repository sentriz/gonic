package ctrlsubsonic

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	playlistp "go.senan.xyz/gonic/playlist"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specidpaths"
)

// pinPlaylistTimes pins file mtimes -- getPlaylists reads them as UpdatedAt.
func pinPlaylistTimes(t *testing.T, f *fixture) {
	t.Helper()
	stable := time.Date(2020, 5, 1, 12, 0, 0, 0, time.UTC)
	paths, err := f.contr.playlistStore.List()
	if err != nil {
		t.Fatalf("list playlists: %v", err)
	}
	for _, p := range paths {
		abs := filepath.Join(f.contr.playlistStore.BasePath(), p)
		if err := os.Chtimes(abs, stable, stable); err != nil {
			t.Fatalf("chtimes playlist: %v", err)
		}
	}
}

func TestGetPlaylists(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pinPlaylistTimes(t, f)
	f.run(t, f.contr.ServeGetPlaylists, f.admin,
		query{url.Values{}, "admin", false},
	)
	f.run(t, f.contr.ServeGetPlaylists, f.alt,
		query{url.Values{}, "alt_sees_public", false},
	)
}

func TestGetPlaylist(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pinPlaylistTimes(t, f)
	f.run(t, f.contr.ServeGetPlaylist, f.admin,
		query{url.Values{"id": {f.sharedPlaylistID()}}, "shared", false},
	)
}

// getPlaylists counts a playlist's songs as getPlaylist lists them: an entry whose file is no longer in
// the library is neither listed nor counted.
func TestGetPlaylistsCountsTheSongsGetPlaylistLists(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// with no podcasts path, every path would look like a podcast episode's
	f.contr.podcastsPath = filepath.Join(t.TempDir(), "podcasts")

	found, err := specidpaths.Locate(f.contr.dbc, *f.trackAB1.SID())
	if err != nil {
		t.Fatalf("locate track: %v", err)
	}
	path := filepath.Join("1", "with-a-gone-song.m3u")
	if err := f.contr.playlistStore.Write(path, &playlistp.Playlist{
		UserID: f.admin.ID,
		Name:   "with a gone song",
		Items:  []string{found.AbsPath(), filepath.Join(f.contr.playlistStore.BasePath(), "gone.flac")},
	}); err != nil {
		t.Fatalf("write playlist: %v", err)
	}
	id := playlistIDEncode(path)

	decode := func(body string) spec.Response {
		var sub spec.SubsonicResponse
		if err := json.Unmarshal([]byte(body), &sub); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return sub.Response
	}
	one := decode(f.query(t, f.contr.ServeGetPlaylist, f.admin, url.Values{"id": {id.String()}})).Playlist
	if one == nil || len(one.List) != 1 || one.SongCount != 1 || one.Duration == 0 {
		t.Fatalf("getPlaylist: want the one song found, got %+v", one)
	}
	var listed *spec.Playlist
	for _, pl := range decode(f.query(t, f.contr.ServeGetPlaylists, f.admin, url.Values{})).Playlists.List {
		if pl.ID == id {
			listed = pl
		}
	}
	if listed == nil {
		t.Fatalf("getPlaylists: playlist not listed")
	}
	if listed.SongCount != one.SongCount || listed.Duration != one.Duration || len(listed.List) != 0 {
		t.Fatalf("getPlaylists: want songCount %d and duration %d without songs, got songCount %d, duration %d, %d songs",
			one.SongCount, one.Duration, listed.SongCount, listed.Duration, len(listed.List))
	}
}

func TestCreateOrUpdatePlaylist(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	// the response id is time-based, so we copy the result to a stable path
	// and golden-test getPlaylist against that instead.
	body := f.query(t, f.contr.ServeCreateOrUpdatePlaylist, f.admin, url.Values{
		"name":   {"new-playlist"},
		"songId": {f.trackAB1.SID().String(), f.trackVA0.SID().String()},
	})
	var sub spec.SubsonicResponse
	if err := json.Unmarshal([]byte(body), &sub); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if sub.Response.Status != "ok" || sub.Response.Playlist == nil {
		t.Fatalf("unexpected response: %s", body)
	}

	createdID := sub.Response.Playlist.ID
	createdPath := playlistIDDecode(createdID)
	created, err := f.contr.playlistStore.Read(createdPath)
	if err != nil {
		t.Fatalf("read created: %v", err)
	}
	_ = f.contr.playlistStore.Delete(createdPath)
	stablePath := filepath.Join("1", "created.m3u")
	created.UpdatedAt = time.Date(2020, 5, 1, 12, 0, 0, 0, time.UTC)
	if err := f.contr.playlistStore.Write(stablePath, created); err != nil {
		t.Fatalf("write: %v", err)
	}
	pinPlaylistTimes(t, f)

	stableID := playlistIDEncode(stablePath).String()
	f.run(t, f.contr.ServeGetPlaylist, f.admin,
		query{url.Values{"id": {stableID}}, "after_create", false},
	)
}

func TestUpdatePlaylist(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	f.query(t, f.contr.ServeUpdatePlaylist, f.admin, url.Values{
		"id":                {f.sharedPlaylistID()},
		"name":              {"updated name"},
		"comment":           {"updated comment"},
		"public":            {"false"},
		"songIndexToRemove": {"0"},
		"songIdToAdd":       {f.trackVA0.SID().String()},
	})
	pinPlaylistTimes(t, f)
	f.run(t, f.contr.ServeGetPlaylist, f.admin,
		query{url.Values{"id": {f.sharedPlaylistID()}}, "after_update", false},
	)
}

func TestDeletePlaylist(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	f.query(t, f.contr.ServeDeletePlaylist, f.admin, url.Values{
		"id": {f.sharedPlaylistID()},
	})
	f.run(t, f.contr.ServeGetPlaylists, f.admin,
		query{url.Values{}, "after_delete", false},
	)
}

func TestGetPlaylistDeniesOtherUsersPrivate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	privateID := writePrivatePlaylist(t, f)

	body := f.query(t, f.contr.ServeGetPlaylist, f.alt, url.Values{
		"id": {privateID},
	})
	var sub spec.SubsonicResponse
	if err := json.Unmarshal([]byte(body), &sub); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if sub.Response.Status != "failed" || sub.Response.Error == nil || sub.Response.Error.Code != 50 {
		t.Fatalf("expected error 50, got: %s", body)
	}
}

func TestDeletePlaylistDeniesOtherUsers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	body := f.query(t, f.contr.ServeDeletePlaylist, f.alt, url.Values{
		"id": {f.sharedPlaylistID()},
	})
	var sub spec.SubsonicResponse
	if err := json.Unmarshal([]byte(body), &sub); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if sub.Response.Status != "failed" || sub.Response.Error == nil || sub.Response.Error.Code != 50 {
		t.Fatalf("expected error 50, got: %s", body)
	}
	if _, err := f.contr.playlistStore.Read(filepath.Join("1", "shared.m3u")); err != nil {
		t.Fatalf("playlist was deleted despite auth failure: %v", err)
	}
}

func TestPlaylistTraversalDenied(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writePrivatePlaylist(t, f)

	encode := func(parts ...string) string {
		return playlistIDEncode(filepath.Join(parts...)).String()
	}
	altID := fmt.Sprint(f.alt.ID)

	cases := []struct {
		name    string
		handler handlerSubsonic
		id      string
	}{
		{"get_cross_user", f.contr.ServeGetPlaylist, encode(altID, "..", "1", "private.m3u")},
		{"delete_cross_user", f.contr.ServeDeletePlaylist, encode(altID, "..", "1", "shared.m3u")},
	}
	for _, tc := range cases {
		body := f.query(t, tc.handler, f.alt, url.Values{"id": {tc.id}, "name": {"x"}})
		var sub spec.SubsonicResponse
		if err := json.Unmarshal([]byte(body), &sub); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		if sub.Response.Status != "failed" || sub.Response.Error == nil {
			t.Fatalf("%s: expected failure, got: %s", tc.name, body)
		}
	}

	if _, err := f.contr.playlistStore.Read(filepath.Join("1", "shared.m3u")); err != nil {
		t.Fatalf("shared playlist deleted via traversal: %v", err)
	}
}

func TestCreatePlaylistIgnoresForeignPath(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	altID := fmt.Sprint(f.alt.ID)

	cases := []struct {
		name string
		path string
	}{
		{"cross_user", filepath.Join("1", "spoof.m3u")},              // admin's namespace
		{"base_root", "spoof.m3u"},                                   // owner defaults to admin
		{"non_numeric_segment", filepath.Join("evilseg", "dos.m3u")}, // would break sanityCheck
		{"escapes_base", filepath.Join("..", "injected.m3u")},        // traversal out of base dir
	}
	for _, tc := range cases {
		body := f.query(t, f.contr.ServeCreateOrUpdatePlaylist, f.alt, url.Values{
			"id":   {playlistIDEncode(tc.path).String()},
			"name": {"x"},
		})
		var sub spec.SubsonicResponse
		if err := json.Unmarshal([]byte(body), &sub); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		if sub.Response.Status != "ok" || sub.Response.Playlist == nil {
			t.Fatalf("%s: unexpected response: %s", tc.name, body)
		}
		// the client path is ignored; the new playlist must land in the caller's own namespace
		createdPath := playlistIDDecode(sub.Response.Playlist.ID)
		if got, _, _ := strings.Cut(createdPath, string(filepath.Separator)); got != altID {
			t.Fatalf("%s: playlist written outside caller namespace: path %q (segment %q, want %q)", tc.name, createdPath, got, altID)
		}
		if _, err := os.Stat(filepath.Join(f.contr.playlistStore.BasePath(), tc.path)); !os.IsNotExist(err) {
			t.Fatalf("%s: file written to attacker path %q: stat err=%v", tc.name, tc.path, err)
		}
	}

	// the playlist subsystem must stay healthy for all users -- no rogue dir breaking sanityCheck
	if _, err := f.contr.playlistStore.List(); err != nil {
		t.Fatalf("playlist store broken after foreign-path creates: %v", err)
	}
}

func writePrivatePlaylist(t *testing.T, f *fixture) string {
	t.Helper()
	relPath := filepath.Join("1", "private.m3u")
	err := f.contr.playlistStore.Write(relPath, &playlistp.Playlist{
		UserID:    f.admin.ID,
		UpdatedAt: time.Date(2020, 5, 1, 12, 0, 0, 0, time.UTC),
		Name:      "private playlist",
		IsPublic:  false,
	})
	if err != nil {
		t.Fatalf("write private playlist: %v", err)
	}
	return playlistIDEncode(relPath).String()
}

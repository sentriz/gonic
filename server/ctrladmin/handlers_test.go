package ctrladmin

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/deps"
	"go.senan.xyz/gonic/infocache/albuminfocache"
	"go.senan.xyz/gonic/infocache/artistinfocache"
	"go.senan.xyz/gonic/lastfm"
	"go.senan.xyz/gonic/lastfm/mockclient"
	"go.senan.xyz/gonic/server/ctrladmin/adminui"
	"go.senan.xyz/gonic/transcode"
)

func TestAdminTemplates(t *testing.T) {
	t.Parallel()

	render := respHandler(adminui.TemplatesFS, func(path string) string { return "/music" + path })
	for _, tc := range []struct {
		page     string
		admin    bool
		contains []string
	}{
		{"login", false, []string{`action="/music/admin/login_do"`}},
		{"not_found", false, []string{"page not found"}},
		{"change_avatar", false, []string{`src="data:image/jpg;base64,YXZhdGFy"`, `action="/music/admin/change_avatar_do?user=listener"`}},
		{"change_password", false, []string{`action="/music/admin/change_password_do?user=listener"`}},
		{"change_username", false, []string{`action="/music/admin/change_username_do?user=listener"`}},
		{"create_user", true, []string{`action="/music/admin/create_user_do"`}},
		{"delete_user", true, []string{`action="/music/admin/delete_user_do?user=listener"`}},
		{"update_lastfm_api_key", true, []string{`action="/music/admin/update_lastfm_api_key_do"`, `value="api-key"`, `href='https://www.last.fm/api/account/create'`}},
		{"home", false, []string{`href="/music/admin/change_username?user=listener"`, "test codec", "client &lt;script&gt;", "api_key=api-key", `<span class="italic text-gray-800">stream</span>`}},
		{"home", true, []string{`action="/music/admin/add_podcast_do"`, "test podcast", `value="test station"`, `href="/music/admin/create_user"`}},
	} {
		t.Run(fmt.Sprintf("%s/admin=%t", tc.page, tc.admin), func(t *testing.T) {
			t.Parallel()

			data := &templateData{
				SelectedUser:               &db.User{Name: "listener", Avatar: []byte("avatar")},
				AllUsers:                   []*db.User{{Name: "listener"}},
				CurrentLastFMAPIKey:        "api-key",
				RequestRoot:                "https://example.com",
				Flashes:                    []any{Flash{Message: "flash <script>", Type: FlashWarning}},
				TranscodePreferences:       []*db.TranscodePreference{{Client: "client <script>", Profile: "test"}},
				TranscodeFormatPreferences: []*db.TranscodeFormatPreference{{Profile: "test"}},
				TranscodeProfiles:          map[string]transcode.Profile{"test": transcode.NewProfile(transcode.Codec{Name: "test codec"}, 0, "")},
				Podcasts:                   []*db.Podcast{{Title: "test podcast"}},
				InternetRadioStations:      []*db.InternetRadioStation{{Name: "test station"}},
			}
			req := httptest.NewRequest(http.MethodGet, "/admin/"+tc.page, nil)
			req = req.WithContext(context.WithValue(req.Context(), CtxUser, &db.User{Name: "user <script>", IsAdmin: tc.admin}))
			page := httptest.NewRecorder()
			render(func(*http.Request) *Response {
				return &Response{template: tc.page + ".tmpl", data: data}
			}).ServeHTTP(page, req)

			require.Equal(t, http.StatusOK, page.Code, page.Body.String())
			require.Equal(t, "text/html; charset=utf-8", page.Header().Get("Content-Type"))
			body := page.Body.String()
			require.Equal(t, 1, strings.Count(body, "<!doctype html>"))
			require.Equal(t, 1, strings.Count(body, "</html>"))
			require.Contains(t, body, `href="/music/admin/static/style.css?v=`)
			require.Contains(t, body, `href="https://github.com/sentriz/gonic"`)
			require.Contains(t, body, "flash &lt;script&gt;")
			require.NotContains(t, body, "<script>")
			requireAdminTemplateStructure(t, body)
			for _, text := range tc.contains {
				require.Contains(t, body, text)
			}
			if tc.page != "login" && tc.page != "not_found" {
				require.Contains(t, body, "welcome user &lt;script&gt;")
				require.Contains(t, body, `href="/music/admin/logout"`)
			}
			if tc.page == "home" && !tc.admin {
				require.NotContains(t, body, `action="/music/admin/add_podcast_do"`)
			}
		})
	}
}

func TestAdminHomeTemplateStates(t *testing.T) {
	t.Parallel()

	render := respHandler(adminui.TemplatesFS, func(path string) string { return "/music" + path })
	for _, tc := range []struct {
		name             string
		user             db.User
		data             templateData
		contains, absent []string
	}{
		{
			name: "unconfigured listener",
			data: templateData{DefaultListenBrainzURL: "https://listenbrainz.org"},
			contains: []string{
				"api key not set", "please ask your admin to set it", "no folders yet",
				`value="https://listenbrainz.org"`,
			},
			absent: []string{
				"/admin/start_scan_", "/admin/create_user", "/admin/update_lastfm_api_key",
				"/admin/add_podcast_do", "/admin/add_internet_radio_station_do",
			},
		},
		{
			name: "unlinked idle admin",
			user: db.User{IsAdmin: true, ListenBrainzURL: "https://custom.example.com"},
			data: templateData{
				CurrentLastFMAPIKey: "key", RequestRoot: "https://example.com",
				DefaultListenBrainzURL: "https://listenbrainz.org",
			},
			contains: []string{
				`href="https://www.last.fm/api/auth/?api_key=key&amp;cb=https://example.com/music/admin/link_lastfm_do"`,
				`href="/music/admin/update_lastfm_api_key"`,
				`action="/music/admin/start_scan_inc_do"`, `action="/music/admin/start_scan_full_do"`,
				`action="/music/admin/link_listenbrainz_do"`, `value="https://custom.example.com"`,
				`action="/music/admin/create_transcode_format_pref_do"`,
			},
			absent: []string{
				"/admin/unlink_lastfm_do", "/admin/unlink_listenbrainz_do", `value="https://listenbrainz.org"`,
			},
		},
		{
			name: "linked scanning admin with all formats configured",
			user: db.User{IsAdmin: true, LastFMSession: "session", ListenBrainzToken: "private-token"},
			data: templateData{
				CurrentLastFMAPIKey: "key", IsScanning: true, TranscodeFormatsExhausted: true,
				RecentFolders: []*db.Album{{RightPath: "artist/album"}},
			},
			contains: []string{
				`action="/music/admin/unlink_lastfm_do"`, `action="/music/admin/unlink_listenbrainz_do"`,
				"scan in progress...", "artist/album",
				`action="/music/admin/create_transcode_pref_do"`,
			},
			absent: []string{
				"www.last.fm/api/auth/", "/admin/link_listenbrainz_do", "/admin/start_scan_",
				"/admin/create_transcode_format_pref_do", "no folders yet", "private-token",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/admin/home", nil)
			req = req.WithContext(context.WithValue(req.Context(), CtxUser, &tc.user))
			page := httptest.NewRecorder()
			render(func(*http.Request) *Response {
				return &Response{template: "home.tmpl", data: &tc.data}
			}).ServeHTTP(page, req)

			require.Equal(t, http.StatusOK, page.Code, page.Body.String())
			body := page.Body.String()
			for _, text := range tc.contains {
				require.Contains(t, body, text)
			}
			for _, text := range tc.absent {
				require.NotContains(t, body, text)
			}
			requireAdminTemplateStructure(t, body)
		})
	}
}

func TestAdminRadioTemplateAttributeEscaping(t *testing.T) {
	t.Parallel()

	station := &db.InternetRadioStation{
		Name:        `radio "quoted" & <tag>`,
		StreamURL:   `https://example.com/stream?a="one"&b=<two>`,
		HomepageURL: `https://example.com/" onfocus="unexpected`,
	}
	render := respHandler(adminui.TemplatesFS, func(path string) string { return path })
	req := httptest.NewRequest(http.MethodGet, "/admin/home", nil)
	req = req.WithContext(context.WithValue(req.Context(), CtxUser, &db.User{IsAdmin: true}))
	page := httptest.NewRecorder()
	render(func(*http.Request) *Response {
		return &Response{template: "home.tmpl", data: &templateData{InternetRadioStations: []*db.InternetRadioStation{station}}}
	}).ServeHTTP(page, req)
	require.Equal(t, http.StatusOK, page.Code, page.Body.String())

	want := map[string]string{"name": station.Name, "streamURL": station.StreamURL, "homepageURL": station.HomepageURL}
	got := map[string]string{}
	tokens := html.NewTokenizer(strings.NewReader(page.Body.String()))
	for tokens.Next() != html.ErrorToken {
		token := tokens.Token()
		if token.Type != html.StartTagToken || token.Data != "input" {
			continue
		}
		var name, value string
		for _, attr := range token.Attr {
			require.NotEqual(t, "onfocus", attr.Key)
			switch attr.Key {
			case "name":
				name = attr.Val
			case "value":
				value = attr.Val
			}
		}
		if _, ok := want[name]; ok && value != "" {
			got[name] = value
		}
	}
	require.ErrorIs(t, tokens.Err(), io.EOF)
	require.Equal(t, want, got)
}

func TestAdminTemplateExecutionErrors(t *testing.T) {
	t.Parallel()

	render := respHandler(adminui.TemplatesFS, func(path string) string { return path })
	for _, tc := range []struct {
		name, template, message string
	}{
		{"missing template", "missing.tmpl", "missing.tmpl"},
		{"missing page data", "change_username.tmpl", "SelectedUser.Name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/admin/test", nil)
			req = req.WithContext(context.WithValue(req.Context(), CtxUser, &db.User{Name: "listener"}))
			page := httptest.NewRecorder()
			render(func(*http.Request) *Response {
				return &Response{template: tc.template}
			}).ServeHTTP(page, req)

			require.Equal(t, http.StatusInternalServerError, page.Code)
			require.Contains(t, page.Body.String(), "executing template:")
			require.Contains(t, page.Body.String(), tc.message)
			require.NotContains(t, page.Body.String(), "<!doctype html>")

			page = httptest.NewRecorder()
			render(func(*http.Request) *Response {
				return &Response{template: "login.tmpl"}
			}).ServeHTTP(page, req)
			require.Equal(t, http.StatusOK, page.Code, page.Body.String())
			require.NotContains(t, page.Body.String(), "executing template:")
			require.Equal(t, 1, strings.Count(page.Body.String(), "<!doctype html>"))
		})
	}
}

func requireAdminTemplateStructure(t *testing.T, body string) {
	t.Helper()

	var stack []string
	tokens := html.NewTokenizer(strings.NewReader(body))
	for tokens.Next() != html.ErrorToken {
		token := tokens.Token()
		switch token.Data {
		case "html", "body", "div", "form":
			switch token.Type {
			case html.StartTagToken:
				stack = append(stack, token.Data)
			case html.EndTagToken:
				require.NotEmpty(t, stack, "unexpected closing tag %s", token.Data)
				require.Equal(t, stack[len(stack)-1], token.Data, "misnested wrapper")
				stack = stack[:len(stack)-1]
			}
		}
	}
	require.ErrorIs(t, tokens.Err(), io.EOF)
	require.Empty(t, stack, "unclosed wrappers")
}

func TestUpdateLastFMLanguage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, previous, submitted, language string
		refresh                             bool
	}{
		{name: "set language", submitted: "de", language: "de", refresh: true},
		{name: "change language", previous: "de", submitted: "fr", language: "fr", refresh: true},
		{name: "restore default", previous: "de", refresh: true},
		{name: "keep language", previous: "de", submitted: " DE ", language: "de"},
		{name: "keep default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbc, err := db.NewMock(deps.DBDriverOptions())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, dbc.Close()) })
			require.NoError(t, dbc.Migrate(db.MigrationContext{}))
			require.NoError(t, dbc.SetSetting(db.LastFMLanguage, tc.previous))

			artist := db.Artist{Name: "artist"}
			album := db.Album{RightPath: "album", TagAlbumArtist: "artist", TagTitle: "album"}
			require.NoError(t, dbc.Create(&artist).Error)
			require.NoError(t, dbc.Create(&album).Error)
			require.NoError(t, dbc.Create(&db.ArtistInfo{ID: artist.ID, LastFMBiography: "cached biography"}).Error)
			require.NoError(t, dbc.Create(&db.AlbumInfo{ID: album.ID, LastFMNotes: "cached notes"}).Error)

			controller := &Controller{dbc: dbc}
			form := url.Values{"api_key": {"key"}, "secret": {"secret"}, "lang": {tc.submitted}}
			req := httptest.NewRequest(http.MethodPost, "/admin/update_lastfm_api_key_do", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			resp := controller.ServeUpdateLastFMAPIKeyDo(req)
			require.Empty(t, resp.flashW)
			require.Equal(t, "/admin/home", resp.redirect)

			get := httptest.NewRequest(http.MethodGet, "/admin/update_lastfm_api_key", nil)
			get = get.WithContext(context.WithValue(get.Context(), CtxUser, &db.User{Name: "admin"}))
			page := httptest.NewRecorder()
			render := respHandler(adminui.TemplatesFS, func(path string) string { return path })
			render(controller.ServeUpdateLastFMAPIKey).ServeHTTP(page, get)
			require.Equal(t, http.StatusOK, page.Code)
			require.Contains(t, page.Body.String(), fmt.Sprintf(`id="lang" name="lang" value="%s"`, tc.language))

			var lookups atomic.Int32
			client := lastfm.NewClientCustom("agent", mockclient.New(t, func(w http.ResponseWriter, r *http.Request) {
				params := r.URL.Query()
				switch params.Get("method") {
				case "artist.getInfo":
					lookups.Add(1)
					require.Equal(t, tc.language, params.Get("lang"))
					require.Equal(t, tc.language != "", params.Has("lang"))
					fmt.Fprint(w, `<lfm><artist><bio><summary>new biography</summary></bio></artist></lfm>`)
				case "album.getInfo":
					lookups.Add(1)
					require.Equal(t, tc.language, params.Get("lang"))
					require.Equal(t, tc.language != "", params.Has("lang"))
					fmt.Fprint(w, `<lfm><album><wiki><content>new notes</content></wiki></album></lfm>`)
				default:
					fmt.Fprint(w, `<lfm></lfm>`)
				}
			}), func() (string, string, string, error) {
				language, err := dbc.GetSetting(db.LastFMLanguage)
				return "key", "secret", language, err
			})
			artistCache := artistinfocache.New(dbc, client, nil)
			albumCache := albuminfocache.New(dbc, client, nil)
			artistInfo, err := artistCache.GetOrLookup(context.Background(), artist.ID)
			require.NoError(t, err)
			albumInfo, err := albumCache.GetOrLookup(context.Background(), album.ID)
			require.NoError(t, err)
			if !tc.refresh {
				require.Equal(t, int32(0), lookups.Load())
				require.Equal(t, "cached biography", artistInfo.LastFMBiography)
				require.Equal(t, "cached notes", albumInfo.LastFMNotes)
				return
			}
			updatedArtist, err := artistCache.GetOrLookup(context.Background(), artist.ID)
			require.NoError(t, err)
			updatedAlbum, err := albumCache.GetOrLookup(context.Background(), album.ID)
			require.NoError(t, err)
			require.Equal(t, int32(2), lookups.Load())
			require.Equal(t, "new biography", updatedArtist.LastFMBiography)
			require.Equal(t, "new notes", updatedAlbum.LastFMNotes)
		})
	}
}

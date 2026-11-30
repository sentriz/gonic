package ctrladmin

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/sessions"
	"github.com/philippta/go-template/html/template"
	"github.com/sentriz/gormstore"

	"go.senan.xyz/gonic"
	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/handlerutil"
	"go.senan.xyz/gonic/lastfm"
	"go.senan.xyz/gonic/podcast"
	"go.senan.xyz/gonic/scanner"
	"go.senan.xyz/gonic/server/ctrladmin/adminui"
	"go.senan.xyz/gonic/transcode"
)

type CtxKey int

const (
	CtxUser CtxKey = iota
	CtxSession
)

type Controller struct {
	*http.ServeMux

	dbc              *db.DB
	sessDB           *gormstore.Store
	scanner          *scanner.Scanner
	podcasts         *podcast.Podcasts
	lastfmClient     *lastfm.Client
	resolveProxyPath ProxyPathResolver
}

type ProxyPathResolver func(in string) string

func New(dbc *db.DB, sessDB *gormstore.Store, scanner *scanner.Scanner, podcasts *podcast.Podcasts, lastfmClient *lastfm.Client, resolveProxyPath ProxyPathResolver) (*Controller, error) {
	c := Controller{
		ServeMux: http.NewServeMux(),

		dbc:              dbc,
		sessDB:           sessDB,
		scanner:          scanner,
		podcasts:         podcasts,
		lastfmClient:     lastfmClient,
		resolveProxyPath: resolveProxyPath,
	}

	resp := respHandler(adminui.TemplatesFS, resolveProxyPath)

	baseChain := withSession(sessDB)
	userChain := handlerutil.Chain(
		baseChain,
		withUserSession(dbc, resolveProxyPath),
	)
	adminChain := handlerutil.Chain(
		userChain,
		withAdminSession,
	)

	c.Handle("GET /static/", http.FileServer(http.FS(adminui.StaticFS)))

	// public routes (creates session)
	c.Handle("GET /login", baseChain(resp(c.ServeLogin)))
	c.Handle("POST /login_do", baseChain(respRaw(c.ServeLoginDo)))

	// user routes (if session is valid)
	c.Handle("GET /logout", userChain(respRaw(c.ServeLogout)))
	c.Handle("GET /home", userChain(resp(c.ServeHome)))
	c.Handle("GET /change_username", userChain(resp(c.ServeChangeUsername)))
	c.Handle("POST /change_username_do", userChain(resp(c.ServeChangeUsernameDo)))
	c.Handle("GET /change_password", userChain(resp(c.ServeChangePassword)))
	c.Handle("POST /change_password_do", userChain(resp(c.ServeChangePasswordDo)))
	c.Handle("GET /change_avatar", userChain(resp(c.ServeChangeAvatar)))
	c.Handle("POST /change_avatar_do", userChain(resp(c.ServeChangeAvatarDo)))
	c.Handle("POST /delete_avatar_do", userChain(resp(c.ServeDeleteAvatarDo)))
	c.Handle("GET /delete_user", userChain(resp(c.ServeDeleteUser)))
	c.Handle("POST /delete_user_do", userChain(resp(c.ServeDeleteUserDo)))

	c.Handle("GET /link_lastfm_do", userChain(resp(c.ServeLinkLastFMDo))) // GET since last.fm redirects the browser back here with a token after auth
	c.Handle("POST /unlink_lastfm_do", userChain(resp(c.ServeUnlinkLastFMDo)))
	c.Handle("POST /link_listenbrainz_do", userChain(resp(c.ServeLinkListenBrainzDo)))
	c.Handle("POST /unlink_listenbrainz_do", userChain(resp(c.ServeUnlinkListenBrainzDo)))

	c.Handle("POST /create_transcode_pref_do", userChain(resp(c.ServeCreateTranscodePrefDo)))
	c.Handle("POST /delete_transcode_pref_do", userChain(resp(c.ServeDeleteTranscodePrefDo)))
	c.Handle("POST /create_transcode_format_pref_do", userChain(resp(c.ServeCreateTranscodeFormatPrefDo)))
	c.Handle("POST /delete_transcode_format_pref_do", userChain(resp(c.ServeDeleteTranscodeFormatPrefDo)))

	// admin routes (if session is valid, and is admin)
	c.Handle("GET /create_user", adminChain(resp(c.ServeCreateUser)))
	c.Handle("POST /create_user_do", adminChain(resp(c.ServeCreateUserDo)))
	c.Handle("GET /update_lastfm_api_key", adminChain(resp(c.ServeUpdateLastFMAPIKey)))
	c.Handle("POST /update_lastfm_api_key_do", adminChain(resp(c.ServeUpdateLastFMAPIKeyDo)))
	c.Handle("POST /start_scan_inc_do", adminChain(resp(c.ServeStartScanIncDo)))
	c.Handle("POST /start_scan_full_do", adminChain(resp(c.ServeStartScanFullDo)))
	c.Handle("POST /add_podcast_do", adminChain(resp(c.ServePodcastAddDo)))
	c.Handle("POST /delete_podcast_do", adminChain(resp(c.ServePodcastDeleteDo)))
	c.Handle("POST /download_podcast_do", adminChain(resp(c.ServePodcastDownloadDo)))
	c.Handle("POST /update_podcast_do", adminChain(resp(c.ServePodcastUpdateDo)))
	c.Handle("POST /add_internet_radio_station_do", adminChain(resp(c.ServeInternetRadioStationAddDo)))
	c.Handle("POST /delete_internet_radio_station_do", adminChain(resp(c.ServeInternetRadioStationDeleteDo)))
	c.Handle("POST /update_internet_radio_station_do", adminChain(resp(c.ServeInternetRadioStationUpdateDo)))

	c.Handle("/", baseChain(resp(c.ServeNotFound)))

	return &c, nil
}

func withSession(sessDB *gormstore.Store) handlerutil.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session, err := sessDB.Get(r, gonic.Name)
			if err != nil {
				http.Error(w, fmt.Sprintf("error getting session: %s", err), 500)
				return
			}
			withSession := context.WithValue(r.Context(), CtxSession, session)
			next.ServeHTTP(w, r.WithContext(withSession))
		})
	}
}

func withUserSession(dbc *db.DB, resolvePath func(string) string) handlerutil.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// session exists at this point
			session := r.Context().Value(CtxSession).(*sessions.Session)
			userID, ok := session.Values["user"].(int)
			if !ok {
				sessAddFlashW(session, []string{"you are not authenticated"})
				sessLogSave(session, w, r)
				http.Redirect(w, r, resolvePath("/admin/login"), http.StatusSeeOther)
				return
			}
			// take username from sesion and add the user row to the context
			user, err := dbc.GetUserByID(userID)
			if err != nil {
				http.Error(w, fmt.Sprintf("error getting user: %s", err), 500)
				return
			}
			if user == nil {
				// the username in the client's session no longer relates to a
				// user in the database (maybe the user was deleted)
				session.Options.MaxAge = -1
				sessLogSave(session, w, r)
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			withUser := context.WithValue(r.Context(), CtxUser, user)
			next.ServeHTTP(w, r.WithContext(withUser))
		})
	}
}

func withAdminSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// session and user exist at this point
		session := r.Context().Value(CtxSession).(*sessions.Session)
		user := r.Context().Value(CtxUser).(*db.User)
		if !user.IsAdmin {
			sessAddFlashW(session, []string{"you are not an admin"})
			sessLogSave(session, w, r)
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type Response struct {
	// code is 200
	template string
	data     *templateData
	// code is 303
	redirect string
	flashN   []string // normal
	flashW   []string // warning
	// code is >= 400
	code int
	err  string
}

type (
	handlerAdmin func(r *http.Request) *Response
)

func respHandler(templateFS embed.FS, resolvePath func(string) string) func(next handlerAdmin) http.Handler {
	tmpl := template.Must(template.
		New("layout").
		Funcs(funcMap()).
		Funcs(template.FuncMap{"path": resolvePath}).
		ParseFS(templateFS, "*.tmpl", "**/*.tmpl"),
	)
	buffPool := sync.Pool{New: func() any { return new(bytes.Buffer) }}

	return func(next handlerAdmin) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			resp := next(r)
			session, ok := r.Context().Value(CtxSession).(*sessions.Session)
			if ok {
				sessAddFlashN(session, resp.flashN)
				sessAddFlashW(session, resp.flashW)
				if err := session.Save(r, w); err != nil {
					http.Error(w, fmt.Sprintf("error saving session: %v", err), 500)
					return
				}
			}
			if resp.redirect != "" {
				http.Redirect(w, r, resolvePath(resp.redirect), http.StatusSeeOther)
				return
			}
			if resp.err != "" {
				http.Error(w, resp.err, resp.code)
				return
			}
			if resp.template == "" {
				http.Error(w, "useless handler return", 500)
				return
			}

			if resp.data == nil {
				resp.data = &templateData{}
			}
			resp.data.Version = gonic.Version
			if session != nil {
				resp.data.Flashes = session.Flashes()
				if err := session.Save(r, w); err != nil {
					http.Error(w, fmt.Sprintf("error saving session: %v", err), 500)
					return
				}
			}
			if user, ok := r.Context().Value(CtxUser).(*db.User); ok {
				resp.data.User = user
			}

			buff := buffPool.Get().(*bytes.Buffer)
			defer buffPool.Put(buff)
			buff.Reset()

			if err := tmpl.ExecuteTemplate(buff, resp.template, resp.data); err != nil {
				http.Error(w, fmt.Sprintf("executing template: %v", err), 500)
				return
			}

			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if resp.code != 0 {
				w.WriteHeader(resp.code)
			}
			if _, err := buff.WriteTo(w); err != nil {
				log.Printf("error writing to response buffer: %v\n", err)
			}
		})
	}
}

func respRaw(h http.HandlerFunc) http.Handler {
	return h // stub
}

type templateData struct {
	// common
	Flashes []any
	User    *db.User
	Version string

	// home
	Stats                      db.Stats
	RequestRoot                string
	RecentFolders              []*db.Album
	AllUsers                   []*db.User
	LastScanTime               time.Time
	IsScanning                 bool
	TranscodePreferences       []*db.TranscodePreference
	TranscodeFormatPreferences []*db.TranscodeFormatPreference
	TranscodeProfiles          map[string]transcode.Profile
	TranscodeProfilesByCodec   map[transcode.CodecName][]string
	TranscodeFormatsExhausted  bool

	CurrentLastFMAPIKey    string
	CurrentLastFMAPISecret string
	CurrentLastFMLanguage  string
	DefaultListenBrainzURL string
	SelectedUser           *db.User

	Podcasts              []*db.Podcast
	InternetRadioStations []*db.InternetRadioStation

	// avatar
	Avatar []byte
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"str": func(in any) string {
			v, _ := json.Marshal(in)
			return string(v)
		},
		"noCache": func(in string) string {
			parsed, _ := url.Parse(in)
			params := parsed.Query()
			params.Set("v", gonic.Version)
			parsed.RawQuery = params.Encode()
			return parsed.String()
		},
		"date": func(in time.Time) string {
			return strings.ToLower(in.Format("Jan 02, 2006"))
		},
		"dateHuman": relativeTime,
		"base64":    base64.StdEncoding.EncodeToString,
		"props": func(parent any, values ...any) map[string]any {
			if len(values)%2 != 0 {
				panic("uneven number of key/value pairs")
			}
			props := map[string]any{}
			for i := 0; i < len(values); i += 2 {
				k, v := fmt.Sprint(values[i]), values[i+1]
				props[k] = v
			}
			var merged = map[string]any{}
			if v := reflect.Indirect(reflect.ValueOf(parent)); v.Kind() == reflect.Struct {
				for f, fv := range v.Fields() {
					if f.IsExported() {
						merged[f.Name] = fv.Interface()
					}
				}
			}
			merged["Props"] = props
			return merged
		},
	}
}

//  utilities

func relativeTime(then time.Time) string {
	return relativeTimeAt(then, time.Now())
}

// relativeTimeAt makes testing easier.
func relativeTimeAt(then, now time.Time) string {
	const (
		day   = 24 * time.Hour
		month = 30 * day
		year  = 12 * month
	)
	elapsed, suffix := now.Sub(then), "ago"
	if then.After(now) {
		elapsed, suffix = then.Sub(now), "from now"
	}
	if elapsed < time.Second {
		return "now"
	}
	if elapsed >= 100*year {
		return "a long while " + suffix
	}
	for _, unit := range []struct {
		duration time.Duration
		name     string
	}{
		{year, "year"},
		{month, "month"},
		{7 * day, "week"},
		{day, "day"},
		{time.Hour, "hour"},
		{time.Minute, "minute"},
		{time.Second, "second"},
	} {
		if elapsed < unit.duration {
			continue
		}
		count := elapsed / unit.duration
		if unit.duration == year {
			if elapsed >= 18*month {
				count = max(2, count)
			}
		}
		name := unit.name
		if count != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s %s", count, name, suffix)
	}
	panic("unreachable")
}

type FlashType string

const (
	FlashNormal  = FlashType("normal")
	FlashWarning = FlashType("warning")
)

type Flash struct {
	Message string
	Type    FlashType
}

// gob registrations are next to each other, in case there's more added later)
//
//nolint:gochecknoinits // for now I think it's nice that our types and their
func init() {
	gob.Register(&Flash{})
}

func sessAddFlashN(s *sessions.Session, messages []string) {
	sessAddFlash(s, messages, FlashNormal)
}

func sessAddFlashW(s *sessions.Session, messages []string) {
	sessAddFlash(s, messages, FlashWarning)
}

func sessAddFlash(s *sessions.Session, messages []string, flashT FlashType) {
	if len(messages) == 0 {
		return
	}
	for i, message := range messages {
		if i > 6 {
			break
		}
		s.AddFlash(Flash{
			Message: message,
			Type:    flashT,
		})
	}
}

func sessLogSave(s *sessions.Session, w http.ResponseWriter, r *http.Request) {
	if err := s.Save(r, w); err != nil {
		log.Printf("error saving session: %v\n", err)
	}
}

// validation

var (
	errValiNoUsername        = errors.New("please enter a username")
	errValiPasswordAllFields = errors.New("please enter the password twice")
	errValiPasswordsNotSame  = errors.New("passwords entered were not the same")
	errValiKeysAllFields     = errors.New("please enter the api key and secret")
)

func validateUsername(username string) error {
	if username == "" {
		return errValiNoUsername
	}
	return nil
}

func validatePasswords(pOne, pTwo string) error {
	if pOne == "" || pTwo == "" {
		return errValiPasswordAllFields
	}
	if !(pOne == pTwo) {
		return errValiPasswordsNotSame
	}
	return nil
}

func validateAPIKey(apiKey, secret string) error {
	if apiKey == "" || secret == "" {
		return errValiKeysAllFields
	}
	return nil
}

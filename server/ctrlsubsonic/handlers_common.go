//nolint:goconst
package ctrlsubsonic

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"uuid"

	"github.com/env25/mpdlrc/lrc"
	"github.com/jinzhu/gorm"
	"golang.org/x/text/language"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/fileutil"
	"go.senan.xyz/gonic/scanner"
	"go.senan.xyz/gonic/scrobble"
	"go.senan.xyz/gonic/server/ctrlsubsonic/params"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specidpaths"
)

func (c *Controller) ServeGetLicence(_ *http.Request) *spec.Response {
	sub := spec.NewResponse()
	sub.Licence = &spec.Licence{
		Valid: true,
	}
	return sub
}

func (c *Controller) ServePing(_ *http.Request) *spec.Response {
	return spec.NewResponse()
}

func (c *Controller) ServeGetOpenSubsonicExtensions(_ *http.Request) *spec.Response {
	sub := spec.NewResponse()
	sub.OpenSubsonicExtensions = &spec.OpenSubsonicExtensions{
		{Name: "transcodeOffset", Versions: []int{1}},
		{Name: "formPost", Versions: []int{1}},
		{Name: "songLyrics", Versions: []int{1, 2}},
		{Name: "topSongsByArtistId", Versions: []int{1}},
		{Name: "transcoding", Versions: []int{1}},
	}
	return sub
}

func (c *Controller) ServeScrobble(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	params := r.Context().Value(CtxParams).(params.Params)

	id, err := params.GetID("id")
	if err != nil {
		return spec.NewError(10, "please provide a `id` parameter")
	}

	optStamp := params.GetOrTime("time", time.Now())
	optSubmission := params.GetOrBool("submission", true)

	var scrobbleTrack scrobble.Track

	switch id.Type {
	case specid.Track:
		var track db.Track
		if err := c.dbc.Preload("Album").First(&track, id.Value).Error; err != nil {
			return spec.NewError(0, "error finding track: %v", err)
		}
		if track.Album == nil {
			return spec.NewError(0, "track has no album %d", track.ID)
		}

		scrobbleTrack.Track = track.TagTitle
		scrobbleTrack.Artist = track.TagTrackArtist
		scrobbleTrack.Album = track.Album.TagTitle
		scrobbleTrack.AlbumArtist = track.Album.TagAlbumArtist
		scrobbleTrack.TrackNumber = uint(track.TagTrackNumber)
		scrobbleTrack.Duration = time.Second * time.Duration(track.Length)
		scrobbleTrack.MusicBrainzID = track.TagBrainzID
		scrobbleTrack.MusicBrainzReleaseID = track.Album.TagBrainzID

		if err := scrobbleStatsUpdateTrack(c.dbc, &track, user.ID, optStamp, optSubmission); err != nil {
			return spec.NewError(0, "error updating stats: %v", err)
		}

	case specid.PodcastEpisode:
		var podcastEpisode db.PodcastEpisode
		if err := c.dbc.Preload("Podcast").First(&podcastEpisode, id.Value).Error; err != nil {
			return spec.NewError(0, "error finding podcast episode: %v", err)
		}

		if err := scrobbleStatsUpdatePodcastEpisode(c.dbc, id.Value); err != nil {
			return spec.NewError(0, "error updating stats: %v", err)
		}
	default:
		return spec.NewError(0, "can't scrobble type %s", id.Type)
	}

	if scrobbleTrack.Track == "" {
		return spec.NewResponse()
	}

	var wg sync.WaitGroup

	scrobbleErrs := make([]error, len(c.scrobblers))
	for i := range c.scrobblers {
		if !c.scrobblers[i].IsUserAuthenticated(*user) {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := c.scrobblers[i].Scrobble(*user, scrobbleTrack, optStamp, optSubmission); err != nil {
				scrobbleErrs[i] = err
			}
		}(i)
	}

	wg.Wait()

	if err := errors.Join(scrobbleErrs...); err != nil {
		return spec.NewError(0, "error when submitting: %v", err)
	}

	return spec.NewResponse()
}

func (c *Controller) ServeGetMusicFolders(_ *http.Request) *spec.Response {
	sub := spec.NewResponse()
	sub.MusicFolders = &spec.MusicFolders{}
	for i, mp := range c.musicPaths {
		alias := mp.Alias
		if alias == "" {
			alias = filepath.Base(mp.Path)
		}
		sub.MusicFolders.List = append(sub.MusicFolders.List, &spec.MusicFolder{ID: i, Name: alias})
	}
	return sub
}

func (c *Controller) ServeStartScan(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	if !user.IsAdmin && !c.scanNonAdmin {
		return spec.NewError(50, "user not admin")
	}
	go func() {
		if _, err := c.scanner.ScanAndClean(scanner.ScanOptions{}); err != nil {
			log.Printf("error while scanning: %v\n", err)
		}
	}()
	return c.ServeGetScanStatus(r)
}

func (c *Controller) ServeGetScanStatus(_ *http.Request) *spec.Response {
	var trackCount int
	if err := c.dbc.Model(db.Track{}).Count(&trackCount).Error; err != nil {
		return spec.NewError(0, "error finding track count: %v", err)
	}

	sub := spec.NewResponse()
	sub.ScanStatus = &spec.ScanStatus{
		Scanning: c.scanner.IsScanning(),
		Count:    trackCount,
	}
	return sub
}

func (c *Controller) ServeGetUser(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)

	sub := spec.NewResponse()
	sub.User = &spec.User{
		Username:          user.Name,
		AdminRole:         user.IsAdmin,
		JukeboxRole:       c.jukebox != nil,
		PodcastRole:       c.podcasts != nil,
		DownloadRole:      true,
		ScrobblingEnabled: true,
		Folder:            []int{1},
	}
	return sub
}

func (c *Controller) ServeNotFound(_ *http.Request) *spec.Response {
	return spec.NewError(70, "view not found")
}

func (c *Controller) ServeGetPlayQueue(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	var queue db.PlayQueue
	err := c.dbc.
		Where("user_id=?", user.ID).
		Find(&queue).
		Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return spec.NewError(0, "error finding play queue: %v", err)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return spec.NewResponse()
	}
	sub := spec.NewResponse()
	sub.PlayQueue = &spec.PlayQueue{}
	sub.PlayQueue.Username = user.Name
	sub.PlayQueue.Position = queue.Position
	sub.PlayQueue.Current = queue.CurrentSID()
	sub.PlayQueue.Changed = queue.UpdatedAt
	sub.PlayQueue.ChangedBy = queue.ChangedBy

	trackIDs := queue.GetItems()
	sub.PlayQueue.List = make([]*spec.TrackChild, 0, len(trackIDs))

	transcodeMeta := streamGetTranscodeMeta(c.dbc, user.ID, params.GetOr("c", ""))

	for _, id := range trackIDs {
		switch id.Type {
		case specid.Track:
			var track spec.TrackRow
			err := c.dbc.
				Scopes(spec.LoadTrackByFolder(user.ID)).
				Where("id=?", id.Value).
				Find(&track).
				Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return spec.NewError(0, "error finding track")
			}
			if track.ID != 0 {
				tc := spec.NewTCTrackByFolder(&track, track.Album)
				tc.TranscodeMeta = transcodeMeta
				sub.PlayQueue.List = append(sub.PlayQueue.List, tc)
			}
		case specid.PodcastEpisode:
			var pe db.PodcastEpisode
			err := c.dbc.
				Where("id=?", id.Value).
				Find(&pe).
				Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return spec.NewError(0, "error finding podcast episode")
			}
			if pe.ID != 0 {
				tc := spec.NewTCPodcastEpisode(&pe)
				tc.TranscodeMeta = transcodeMeta
				sub.PlayQueue.List = append(sub.PlayQueue.List, tc)
			}
		}
	}
	return sub
}

func (c *Controller) ServeSavePlayQueue(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	tracks, err := params.GetIDList("id")
	if err != nil {
		return spec.NewError(10, "please provide some `id` parameters")
	}
	trackIDs := make([]specid.ID, 0, len(tracks))
	for _, id := range tracks {
		if (id.Type == specid.Track) || (id.Type == specid.PodcastEpisode) {
			trackIDs = append(trackIDs, id)
		}
	}
	if len(trackIDs) == 0 {
		return spec.NewError(10, "no track ids provided")
	}
	user := r.Context().Value(CtxUser).(*db.User)
	var queue db.PlayQueue
	if err := c.dbc.Where("user_id=?", user.ID).First(&queue).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return spec.NewError(0, "error finding play queue: %v", err)
	}
	queue.UserID = user.ID
	queue.Current = params.GetOrID("current", specid.ID{}).String()
	queue.Position = params.GetOrInt("position", 0)
	queue.ChangedBy = params.GetOr("c", "") // must exist, middleware checks
	queue.SetItems(trackIDs)
	if err := c.dbc.Save(&queue).Error; err != nil {
		return spec.NewError(0, "error saving play queue: %v", err)
	}
	return spec.NewResponse()
}

func (c *Controller) ServeGetSong(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	id, err := params.GetID("id")
	if err != nil {
		return spec.NewError(10, "provide an `id` parameter")
	}
	var track spec.TrackRow
	err = c.dbc.
		Scopes(spec.LoadTrackByTags(user.ID)).
		Where("id=?", id.Value).
		First(&track).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return spec.NewError(70, "couldn't find a track with that id")
	}
	if err != nil {
		return spec.NewError(0, "error finding track: %v", err)
	}

	transcodeMeta := streamGetTranscodeMeta(c.dbc, user.ID, params.GetOr("c", ""))

	sub := spec.NewResponse()
	sub.Track = spec.NewTrackByTags(params.GetOr("c", ""), &track, track.Album)

	sub.Track.TranscodeMeta = transcodeMeta

	return sub
}

func (c *Controller) ServeGetRandomSongs(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	var tracks []*spec.TrackRow
	q := c.dbc.DB.
		Scopes(spec.LoadTrackByTags(user.ID)).
		Limit(params.GetOrInt("size", 10)).
		Joins("JOIN albums ON tracks.album_id=albums.id").
		Order(gorm.Expr("random()"))
	if year, err := params.GetInt("fromYear"); err == nil {
		q = q.Where("albums.tag_year >= ?", year)
	}
	if year, err := params.GetInt("toYear"); err == nil {
		q = q.Where("albums.tag_year <= ?", year)
	}
	if genre, err := params.Get("genre"); err == nil {
		q = q.Joins("JOIN track_genres ON track_genres.track_id=tracks.id")
		q = q.Joins("JOIN genres ON genres.id=track_genres.genre_id AND genres.name=?", genre)
	}
	q = q.Scopes(spec.WithAlbumRootDir(getMusicFolder(c.musicPaths, params)))
	if err := q.Find(&tracks).Error; err != nil {
		return spec.NewError(10, "get random songs: %v", err)
	}
	sub := spec.NewResponse()
	sub.RandomTracks = &spec.RandomTracks{}
	sub.RandomTracks.List = make([]*spec.TrackChild, len(tracks))

	client := params.GetOr("c", "")
	transcodeMeta := streamGetTranscodeMeta(c.dbc, user.ID, client)

	for i, track := range tracks {
		sub.RandomTracks.List[i] = spec.NewTrackByTags(client, track, track.Album)
		sub.RandomTracks.List[i].TranscodeMeta = transcodeMeta
	}
	return sub
}

var errUnknownPlaylistEntry = errors.New("unknown playlist entry")

func (c *Controller) ServeJukebox(r *http.Request) *spec.Response { // nolint:gocyclo
	if c.jukebox == nil {
		return spec.NewError(0, "jukebox not enabled")
	}

	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	trackPaths := func(ids []specid.ID) ([]string, error) {
		var paths []string
		for _, id := range ids {
			r, err := specidpaths.Locate(c.dbc, id)
			if err != nil {
				return nil, fmt.Errorf("find track by id: %w", err)
			}
			paths = append(paths, r.AbsPath())
		}
		return paths, nil
	}
	getSpecStatus := func() (*spec.JukeboxStatus, error) {
		status, err := c.jukebox.GetStatus()
		if err != nil {
			return nil, fmt.Errorf("get status: %w", err)
		}
		return &spec.JukeboxStatus{
			CurrentIndex: status.CurrentIndex,
			Playing:      status.Playing,
			Gain:         float64(status.GainPct) / 100.0,
			Position:     status.Position,
		}, nil
	}
	getSpecPlaylist := func() ([]*spec.TrackChild, error) {
		var ret []*spec.TrackChild
		playlist, err := c.jukebox.GetPlaylist()
		if err != nil {
			return nil, fmt.Errorf("get playlist: %w", err)
		}
		for _, path := range playlist {
			id, err := specidpaths.Lookup(c.dbc, MusicPaths(c.musicPaths), c.podcastsPath, path)
			if err != nil {
				return nil, fmt.Errorf("fetch track: %w", err)
			}
			switch id.Type {
			case specid.Track:
				var track spec.TrackRow
				if err := c.dbc.
					Scopes(spec.LoadTrackByTags(user.ID)).
					Where("id=?", id.Value).
					Find(&track).Error; err != nil {
					return nil, fmt.Errorf("load track: %w", err)
				}
				ret = append(ret, spec.NewTrackByTags(params.GetOr("c", ""), &track, track.Album))
			case specid.InternetRadioStation:
				var irs db.InternetRadioStation
				if err := c.dbc.Where("id=?", id.Value).Find(&irs).Error; err != nil {
					return nil, fmt.Errorf("load internet radio station: %w", err)
				}
				ret = append(ret, spec.NewTCInternetRadioStation(&irs))
			case specid.PodcastEpisode:
				var pe db.PodcastEpisode
				if err := c.dbc.Preload("Podcast").Where("id=?", id.Value).Find(&pe).Error; err != nil {
					return nil, fmt.Errorf("load podcast episode: %w", err)
				}
				ret = append(ret, spec.NewTCPodcastEpisode(&pe))
			default:
				return nil, fmt.Errorf("%q: %w", path, errUnknownPlaylistEntry)
			}
		}
		return ret, nil
	}

	switch act, _ := params.Get("action"); act {
	case "set":
		ids := params.GetOrIDList("id", nil)
		paths, err := trackPaths(ids)
		if err != nil {
			return spec.NewError(0, "error creating playlist items: %v", err)
		}
		if err := c.jukebox.SetPlaylist(paths); err != nil {
			return spec.NewError(0, "error setting playlist: %v", err)
		}
	case "add":
		ids := params.GetOrIDList("id", nil)
		paths, err := trackPaths(ids)
		if err != nil {
			return spec.NewError(10, "error creating playlist items: %v", err)
		}
		if err := c.jukebox.AppendToPlaylist(paths); err != nil {
			return spec.NewError(0, "error appending to playlist: %v", err)
		}
	case "clear":
		if err := c.jukebox.ClearPlaylist(); err != nil {
			return spec.NewError(0, "error clearing playlist: %v", err)
		}
	case "remove":
		index, err := params.GetInt("index")
		if err != nil {
			return spec.NewError(10, "please provide an id for remove actions")
		}
		if err := c.jukebox.RemovePlaylistIndex(index); err != nil {
			return spec.NewError(0, "error removing: %v", err)
		}
	case "stop":
		if err := c.jukebox.Pause(); err != nil {
			return spec.NewError(0, "error stopping: %v", err)
		}
	case "start":
		if err := c.jukebox.Play(); err != nil {
			return spec.NewError(0, "error starting: %v", err)
		}
	case "skip":
		index, err := params.GetInt("index")
		if err != nil {
			return spec.NewError(10, "please provide an index for skip actions")
		}
		offset, _ := params.GetInt("offset")
		if err := c.jukebox.SkipToPlaylistIndex(index, offset); err != nil {
			return spec.NewError(0, "error skipping: %v", err)
		}
	case "get":
		specPlaylist, err := getSpecPlaylist()
		if err != nil {
			return spec.NewError(10, "error getting spec playlist: %v", err)
		}
		status, err := getSpecStatus()
		if err != nil {
			return spec.NewError(10, "error getting status: %v", err)
		}
		sub := spec.NewResponse()
		sub.JukeboxPlaylist = &spec.JukeboxPlaylist{
			JukeboxStatus: status,
			List:          specPlaylist,
		}
		return sub
	case "setGain":
		gain, err := params.GetFloat("gain")
		if err != nil {
			return spec.NewError(10, "please provide a valid gain param")
		}
		if err := c.jukebox.SetVolumePct(int(math.Min(gain, 1) * 100)); err != nil {
			return spec.NewError(0, "error setting gain: %v", err)
		}
	}
	// all actions except get are expected to return a status
	status, err := getSpecStatus()
	if err != nil {
		return spec.NewError(10, "error getting status: %v", err)
	}
	sub := spec.NewResponse()
	sub.JukeboxStatus = status
	return sub
}

func (c *Controller) ServeGetLyrics(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	artist, _ := params.Get("artist")
	title, _ := params.Get("title")

	var track db.Track
	err := c.dbc.
		Preload("Album").
		Joins("JOIN track_credits ON track_credits.track_id = tracks.id AND track_credits.role = ?", db.RoleArtist).
		Joins("JOIN artists ON artists.id = track_credits.artist_id").
		Where("tracks.tag_title LIKE ? AND artists.name LIKE ?", title, artist).
		First(&track).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return spec.NewError(70, "couldn't find a track with that id")
	}
	if err != nil {
		return spec.NewError(0, "lyrics: %v", err)
	}

	sub := spec.NewResponse()

	sub.Lyrics = &spec.Lyrics{
		Artist: track.TagTrackArtist,
		Title:  track.TagTitle,
		Value:  "",
	}

	lyrics, err := c.lyricsAll(track, false)
	if err != nil {
		return spec.NewError(0, "get lyrics: %v", err)
	}
	if len(lyrics) == 0 {
		return sub
	}

	// prefer unsynced for this endpoint
	slices.SortFunc(lyrics, func(a, b *spec.StructuredLyrics) int {
		if a.Synced {
			return +1
		}
		return -1
	})

	lyric := lyrics[0]

	var lines []string
	for _, l := range lyric.Lines {
		lines = append(lines, l.Value)
	}

	sub.Lyrics.Value = strings.Join(lines, "\n")

	return sub
}

func (c *Controller) ServeGetLyricsBySongID(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	id, err := params.GetID("id")
	if err != nil {
		return spec.NewError(10, "provide an `id` parameter")
	}

	var track db.Track
	q := c.dbc.
		Preload("Album").
		Where("id=?", id.Value).
		First(&track)
	if err := q.Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return spec.NewError(70, "couldn't find a track with that id")
		} else {
			return spec.NewError(0, "lyrics: %v", err)
		}
	}

	sub := spec.NewResponse()
	sub.LyricsList = &spec.LyricsList{
		StructuredLyrics: []*spec.StructuredLyrics{},
	}

	structuredLyrics, err := c.lyricsAll(track, params.GetOrBool("enhanced", false))
	if err != nil {
		return spec.NewError(0, "get lyrics: %v", err)
	}

	sub.LyricsList.StructuredLyrics = structuredLyrics

	return sub
}

func (c *Controller) lyricsAll(track db.Track, enhanced bool) ([]*spec.StructuredLyrics, error) {
	var r []*spec.StructuredLyrics

	fromTags, err := lyricsFromTags(track)
	if err != nil {
		return nil, fmt.Errorf("from tags: %w", err)
	}
	if fromTags != nil {
		r = append(r, fromTags)
	}

	fromFile, err := lyricsFromFile(track)
	if err != nil {
		return nil, fmt.Errorf("from file: %w", err)
	}
	if fromFile != nil {
		r = append(r, fromFile)
	}

	fromFileUnsynced, err := lyricsFromFileUnsynced(track)
	if err != nil {
		return nil, fmt.Errorf("from file unsynced: %w", err)
	}
	if fromFileUnsynced != nil {
		r = append(r, fromFileUnsynced)
	}

	if !enhanced {
		return r, nil
	}
	if len(r) == 0 {
		return []*spec.StructuredLyrics{}, nil
	}

	var hasMain bool
	for _, lyrics := range r {
		lyrics.Kind = "main"
		hasMain = hasMain || lyricsHasText(lyrics)
	}
	if hasMain {
		r = append(r, c.lyricsFromTranslations(track)...)
	}

	return r, nil
}

func lyricsHasText(lyrics *spec.StructuredLyrics) bool {
	return lyrics != nil && slices.ContainsFunc(lyrics.Lines, func(line spec.Lyric) bool {
		return strings.TrimSpace(line.Value) != ""
	})
}

// Accept language, optional script and optional region (e.g. pt-BR or zh-Hant).
var lyricsLanguageSuffix = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z]{4})?(-([A-Za-z]{2}|[0-9]{3}))?$`)

// lyricsTranslationLanguage implements the <track>.<language>.lrc naming convention.
// Use literal prefix matching rather than globbing: track names can contain
// characters such as brackets, question marks and asterisks.
func lyricsTranslationLanguage(stem, name string) (string, bool) {
	suffix, ok := strings.CutPrefix(name, stem+".")
	if !ok || !strings.HasSuffix(suffix, ".lrc") {
		return "", false
	}
	code := strings.TrimSuffix(suffix, ".lrc")
	if !lyricsLanguageSuffix.MatchString(code) {
		return "", false
	}
	tag, err := language.Parse(code)
	if err != nil {
		return "", false
	}
	base, _, _ := tag.Raw()
	if base.String() == "und" || base.String() == "xxx" {
		return "", false
	}
	return tag.String(), true
}

// Translations are optional: a missing or unreadable sidecar must not prevent
// clients from receiving the original lyrics.
func (c *Controller) lyricsFromTranslations(track db.Track) []*spec.StructuredLyrics {
	filePath := track.AbsPath()
	fileDir := filepath.Dir(filePath)
	fileName := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	entries, err := os.ReadDir(fileDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		log.Printf("lyrics: read translation directory %q: %v", fileDir, err)
		return nil
	}

	// An LRC belonging to another audio file is not a translation, even if
	// that file's stem ends in a valid language code.
	audioStems := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, fileName+".") {
			continue
		}
		if c.tagReader.CanRead(filepath.Join(fileDir, name)) {
			audioStems[strings.TrimSuffix(name, filepath.Ext(name))] = true
		}
	}

	var result []*spec.StructuredLyrics
	seen := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		lang, ok := lyricsTranslationLanguage(fileName, name)
		if !ok || seen[lang] || !entry.Type().IsRegular() || audioStems[strings.TrimSuffix(name, ".lrc")] {
			continue
		}
		path := filepath.Join(fileDir, name)
		lyrics, err := lyricsFromLRC(track, path)
		if err != nil {
			log.Printf("lyrics: read translation %q: %v", path, err)
			continue
		}
		if !lyricsHasText(lyrics) {
			continue
		}
		lyrics.Lang = lang
		lyrics.Kind = "translation"
		result = append(result, lyrics)
		seen[lang] = true
	}
	return result
}

func lyricsFromTags(track db.Track) (*spec.StructuredLyrics, error) {
	if track.TagLyrics == "" {
		return nil, nil
	}

	r := spec.StructuredLyrics{
		Lang:          "xxx",
		DisplayArtist: cmp.Or(track.TagTrackArtistCredit, track.TagTrackArtist),
		DisplayTitle:  track.TagTitle,
	}

	times, lrc, err := lrc.ParseString(track.TagLyrics)
	if err != nil {
		return nil, err
	}

	if len(times) > 0 {
		lines := make([]spec.Lyric, len(times))
		for i, time := range times {
			start := time.Milliseconds()
			lines[i] = spec.Lyric{
				Start: &start,
				Value: strings.TrimSpace(lrc[i]),
			}
		}

		r.Synced = true
		r.Lines = lines

		return &r, nil
	}

	rawLines := strings.Split(track.TagLyrics, "\n")

	lines := make([]spec.Lyric, 0, len(rawLines))
	for _, line := range rawLines {
		lines = append(lines, spec.Lyric{
			Value: strings.TrimSpace(line),
		})
	}

	r.Lines = lines

	return &r, nil
}

func lyricsFromFile(track db.Track) (*spec.StructuredLyrics, error) {
	filePath := track.AbsPath()
	fileDir := filepath.Dir(filePath)
	fileName := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))

	return lyricsFromLRC(track, filepath.Join(fileDir, fileName+".lrc"))
}

func lyricsFromLRC(track db.Track, path string) (*spec.StructuredLyrics, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	lrcContent, err := io.ReadAll(fileutil.StripBOM(file))
	if err != nil {
		return nil, err
	}

	times, lrc, err := lrc.Parse(lrcContent)
	if err != nil {
		return nil, err
	}

	lines := make([]spec.Lyric, len(times))
	for i, time := range times {
		start := time.Milliseconds()
		lines[i] = spec.Lyric{
			Start: &start,
			Value: strings.TrimSpace(lrc[i]),
		}
	}

	r := spec.StructuredLyrics{
		Lang:          "xxx",
		Synced:        true,
		Lines:         lines,
		DisplayArtist: cmp.Or(track.TagTrackArtistCredit, track.TagTrackArtist),
		DisplayTitle:  track.TagTitle,
	}

	return &r, nil
}

func lyricsFromFileUnsynced(track db.Track) (*spec.StructuredLyrics, error) {
	filePath := track.AbsPath()
	fileDir := filepath.Dir(filePath)
	fileName := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))

	file, err := os.Open(filepath.Join(fileDir, fileName+".txt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	text, err := io.ReadAll(fileutil.StripBOM(file))
	if err != nil {
		return nil, err
	}

	r := spec.StructuredLyrics{
		Lang:          "xxx",
		DisplayArtist: cmp.Or(track.TagTrackArtistCredit, track.TagTrackArtist),
		DisplayTitle:  track.TagTitle,
	}

	rawLines := strings.Split(string(text), "\n")

	lines := make([]spec.Lyric, 0, len(rawLines))
	for _, line := range rawLines {
		lines = append(lines, spec.Lyric{
			Value: strings.TrimSpace(line),
		})
	}

	r.Lines = lines

	return &r, nil
}

func scrobbleStatsUpdateTrack(dbc *db.DB, track *db.Track, userID int, playTime time.Time, submission bool) error {
	var play db.TrackPlay
	if err := dbc.Where("track_id=? AND user_id=?", track.ID, userID).First(&play).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("find stat: %w", err)
	}
	play.TrackID = track.ID
	play.UserID = userID
	if submission {
		play.Count++
		play.Length += track.Length
	}
	if playTime.After(play.Time) {
		play.Time = playTime
	}
	if err := dbc.Save(&play).Error; err != nil {
		return fmt.Errorf("save stat: %w", err)
	}
	return nil
}

func scrobbleStatsUpdatePodcastEpisode(dbc *db.DB, peID int) error {
	var pe db.PodcastEpisode
	if err := dbc.Where("id=?", peID).First(&pe).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("find podcast episode: %w", err)
	}

	pe.ModifiedAt = time.Now()

	if err := dbc.Save(&pe).Error; err != nil {
		return fmt.Errorf("save podcast episode: %w", err)
	}
	return nil
}

// findAlbumPage finds one page of albums, ordered and filtered by q. it pages the album ids
// first so that load - which selects the expensive per album aggregates - runs for that page
// only, then restores the page's order.
func findAlbumPage(q *gorm.DB, offset, limit int, load func(*gorm.DB) *gorm.DB) ([]*spec.AlbumRow, error) {
	var ids []int
	if err := q.
		Model(&db.Album{}).
		Group("albums.id").
		Offset(offset).
		Limit(limit).
		Pluck("albums.id", &ids).
		Error; err != nil {
		return nil, fmt.Errorf("find album ids: %w", err)
	}

	var albums []*spec.AlbumRow
	if err := q.New().
		Scopes(load).
		Where("albums.id IN (?)", ids).
		Find(&albums).
		Error; err != nil {
		return nil, fmt.Errorf("find albums: %w", err)
	}

	positions := make(map[int]int, len(ids))
	for i, id := range ids {
		positions[id] = i
	}
	slices.SortFunc(albums, func(a, b *spec.AlbumRow) int {
		return cmp.Compare(positions[a.ID], positions[b.ID])
	})

	return albums, nil
}

func getMusicFolder(musicPaths []MusicPath, p params.Params) string {
	idx, err := p.GetInt("musicFolderId")
	if err != nil {
		return ""
	}
	if idx < 0 || idx >= len(musicPaths) {
		return os.DevNull
	}
	return musicPaths[idx].Path
}

// buildFuzzy converts a Subsonic search query into a SQL LIKE pattern.
// A trailing "*" is treated as a prefix wildcard (clients such as iSub append
// it to signal "starts with"): "Abigail*" → "abigail%". Without a trailing
// "*", a substring pattern is returned: "foo bar" → "%foo%bar%".
func buildFuzzy(query string) string {
	prefix := strings.HasSuffix(query, "*")
	if prefix {
		query = query[:len(query)-1]
	}
	fuzzy := strings.Join(strings.Fields(query), "%")
	fuzzy = strings.ToLower(fuzzy)
	if prefix {
		return fuzzy + "%"
	}
	return "%" + fuzzy + "%"
}

func validUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}

func lowerUDecOrHash(in string) string {
	inRunes := []rune(in)
	if len(inRunes) == 0 {
		return ""
	}
	lower := unicode.ToLower(inRunes[0])
	if !unicode.IsLetter(lower) {
		return "#"
	}
	return string(lower)
}

func (c *Controller) ServeGetNowPlaying(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)

	var plays []*db.TrackPlay
	err := c.dbc.
		Preload("User").
		Where("id = (SELECT tp.id FROM track_plays tp WHERE tp.user_id = track_plays.user_id ORDER BY tp.time DESC, tp.id DESC LIMIT 1)").
		Where("time > ?", time.Now().Add(-time.Hour)).
		Order("time DESC").
		Find(&plays).
		Error
	if err != nil {
		return spec.NewError(0, "find track plays: %v", err)
	}

	client := params.GetOr("c", "")
	transcodeMeta := streamGetTranscodeMeta(c.dbc, user.ID, client)

	sub := spec.NewResponse()
	sub.NowPlaying = &spec.NowPlaying{List: []*spec.NowPlayingEntry{}}
	for _, play := range plays {
		var track spec.TrackRow
		err := c.dbc.DB.
			Scopes(spec.LoadTrackByTags(user.ID)).
			First(&track, play.TrackID).
			Error
		if err != nil {
			return spec.NewError(0, "find track: %v", err)
		}

		child := spec.NewTrackByTags(client, &track, track.Album)
		child.TranscodeMeta = transcodeMeta

		sub.NowPlaying.List = append(sub.NowPlaying.List, &spec.NowPlayingEntry{
			TrackChild: *child,
			Username:   play.User.Name,
			MinutesAgo: int(time.Since(play.Time).Minutes()),
			PlayerID:   play.UserID,
		})
	}
	return sub
}

package ctrlsubsonic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/djherbis/times"
	"github.com/jinzhu/gorm"
	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	"golang.org/x/image/tiff"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/fileutil"
	"go.senan.xyz/gonic/infocache/artistinfocache"
	"go.senan.xyz/gonic/playlist"
	"go.senan.xyz/gonic/server/ctrlsubsonic/params"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specidpaths"
	"go.senan.xyz/gonic/tags"
	"go.senan.xyz/gonic/transcode"
)

// "raw" handlers are ones that don't always return a spec response.
// it could be a file, stream, etc. so you must either
//   a) write to response writer
//   b) return a non-nil spec.Response
//  _but not both_

const (
	coverDefaultSize = 600
)

var (
	//nolint:gochecknoglobals
	// after the image is decoded with image.Decode, we use the "format" param as the extension
	coverCacheFormats = []string{
		"jpeg", // from image.RegisterFormat("jpeg") @ image/jpeg/reader.go
		"png",  // from image.RegisterFormat("png")  @ image/png/reader.go
		"gif",  // from image.RegisterFormat("gif")  @ image/gif/reader.go
		"bmp",  // from image.RegisterFormat("bmp")  @ golang.org/x/image/bmp/reader.go
		"tiff", // from image.RegisterFormat("tiff") @ golang.org/x/image/tiff/reader.go
	}
)

func (c *Controller) ServeGetCoverArt(w http.ResponseWriter, r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	id, err := params.GetID("id")
	if err != nil {
		return spec.NewError(10, "please provide an `id` parameter")
	}

	size := params.GetOrInt("size", coverDefaultSize)
	if size <= 0 {
		return spec.NewError(0, "invalid size")
	}

	user := r.Context().Value(CtxUser).(*db.User)
	sourcePath, openCover, err := coverFor(c.dbc, c.artistInfoCache, c.playlistStore, c.tagReader, user.ID, id)
	if errors.Is(err, errCoverForbidden) {
		return spec.NewError(50, "not allowed to read cover %q: %v", id, err)
	}
	if err != nil {
		return spec.NewError(70, "couldn't find cover %q: %v", id, err)
	}

	var sourceChanged time.Time
	if sourcePath != "" {
		ts, err := times.Stat(sourcePath)
		if err != nil {
			return spec.NewError(70, "couldn't find cover %q: %v", id, err)
		}
		sourceChanged = ts.ModTime()
		if ts.HasChangeTime() && ts.ChangeTime().After(sourceChanged) {
			sourceChanged = ts.ChangeTime()
		}
	}

	c.coverCache.RLock()
	defer c.coverCache.RUnlock()

	// cached cover could exist for any supported format
	cachePath, err := findCachedCover(c.coverCache.Path(), id.String(), size)
	if err != nil && !os.IsNotExist(err) {
		log.Printf("error checking cache: %v", err)
		return nil
	}

	serve := func(p string) {
		w.Header().Set("Cache-Control", "public, max-age=1209600")
		http.ServeFile(w, r, p) //nolint:gosec // p is contained to the cover cache dir via fileutil.SafeJoin
	}

	if cachePath != "" {
		if isCachedCoverFresh(cachePath, sourceChanged) {
			_ = os.Chtimes(cachePath, time.Now(), time.Now()) // touch for LRU eviction
			serve(cachePath)
			return nil
		}
		_ = os.Remove(cachePath) //nolint:gosec // cachePath is contained to the cover cache dir via fileutil.SafeJoin
	}

	reader, err := openCover()
	if err != nil {
		return spec.NewError(70, "couldn't find cover %q: %v", id, err)
	}
	defer reader.Close()

	img, format, err := image.Decode(reader)
	if err != nil {
		return spec.NewError(0, "decode for cover %q: %v", id, err)
	}

	// don't upscale
	minSize := min(size, max(img.Bounds().Dx(), img.Bounds().Dy()))

	cachePath, err = fileutil.SafeJoin(c.coverCache.Path(), coverCacheFilename(id.String(), minSize, format))
	if err != nil {
		return spec.NewError(0, "bad cover id %q: %v", id, err)
	}

	if minSize != size {
		// we down sized, check cache again
		if isCachedCoverFresh(cachePath, sourceChanged) {
			_ = os.Chtimes(cachePath, time.Now(), time.Now()) // touch for LRU eviction
			serve(cachePath)
			return nil
		}
	}

	bounds := img.Bounds()
	longest := max(bounds.Dx(), bounds.Dy())
	width := max(1, bounds.Dx()*minSize/longest)
	height := max(1, bounds.Dy()*minSize/longest)
	resized := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(resized, resized.Bounds(), img, bounds, draw.Src, nil)

	file, err := os.Create(cachePath) //nolint:gosec // cachePath is contained to the cover cache dir via fileutil.SafeJoin
	if err != nil {
		return spec.NewError(0, "saving cover %q: %v", id, err)
	}
	if err := errors.Join(encodeCover(file, resized, format), file.Close()); err != nil {
		return spec.NewError(0, "saving cover %q: %v", id, err)
	}

	serve(cachePath)
	return nil
}

func encodeCover(w io.Writer, img image.Image, format string) error {
	switch format {
	case "jpeg":
		return jpeg.Encode(w, img, &jpeg.Options{Quality: 95})
	case "png":
		return png.Encode(w, img)
	case "gif":
		return gif.Encode(w, img, nil)
	case "bmp":
		return bmp.Encode(w, img)
	case "tiff":
		return tiff.Encode(w, img, &tiff.Options{Compression: tiff.Deflate, Predictor: true})
	default:
		return fmt.Errorf("unsupported cover format %q", format)
	}
}

func coverCacheFilename(idStr string, size int, format string) string {
	return fmt.Sprintf("%s-%d.%s", idStr, size, format)
}

func findCachedCover(cacheDir, idStr string, size int) (string, error) {
	for _, format := range coverCacheFormats {
		cachePath, err := fileutil.SafeJoin(cacheDir, coverCacheFilename(idStr, size, format))
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(cachePath); err == nil {
			return cachePath, nil
		}
	}
	return "", os.ErrNotExist
}

func isCachedCoverFresh(cachePath string, sourceChanged time.Time) bool {
	info, err := os.Stat(cachePath) //nolint:gosec // cachePath is contained to the cover cache dir via fileutil.SafeJoin
	return err == nil && !info.ModTime().Before(sourceChanged)
}

var (
	errCoverNotFound  = errors.New("could not find a cover with that id")
	errCoverEmpty     = errors.New("no cover found")
	errCoverForbidden = errors.New("forbidden")
)

// TODO: can we use specidpaths.Locate here?
func coverFor(dbc *db.DB, artistInfoCache *artistinfocache.ArtistInfoCache, playlistStore *playlist.Store, tagReader tags.Reader, userID int, id specid.ID) (string, func() (io.ReadCloser, error), error) {
	var path string
	var err error
	switch id.Type {
	case specid.Artist:
		return "", func() (io.ReadCloser, error) { return coverForArtist(artistInfoCache, id.Value) }, nil
	case specid.Track:
		path, err = coverPathForTrack(dbc, id.Value)
		return path, func() (io.ReadCloser, error) { return coverForTrack(tagReader, path) }, err
	case specid.Album:
		path, err = coverPathForAlbum(dbc, id.Value)
	case specid.Podcast:
		path, err = coverPathForPodcast(dbc, id.Value)
	case specid.PodcastEpisode:
		path, err = coverPathForPodcastEpisode(dbc, id.Value)
	case specid.Playlist:
		path, err = coverPathForPlaylist(playlistStore, userID, id)
	default:
		return "", nil, errCoverNotFound
	}
	return path, func() (io.ReadCloser, error) { return os.Open(path) }, err //nolint:gosec // path is from db, populated by scanner, or validated via SafeJoin
}

func coverPathForAlbum(dbc *db.DB, id int) (string, error) {
	var folder db.Album
	err := dbc.DB.
		Select("id, root_dir, left_path, right_path, cover").
		First(&folder, id).
		Error
	if err != nil {
		return "", fmt.Errorf("select album: %w", err)
	}
	if folder.Cover == "" {
		return "", errCoverEmpty
	}
	return filepath.Join(folder.RootDir, folder.LeftPath, folder.RightPath, folder.Cover), nil
}

func coverForArtist(artistInfoCache *artistinfocache.ArtistInfoCache, id int) (io.ReadCloser, error) {
	info, err := artistInfoCache.Get(context.Background(), id)
	if err != nil {
		return nil, fmt.Errorf("get artist info from cache: %w", err)
	}
	if info.ImageURL == "" {
		return nil, fmt.Errorf("%w: cache miss", errCoverEmpty)
	}
	resp, err := http.Get(info.ImageURL) //nolint:gosec // url comes from trusted lastfm artist info cache
	if err != nil {
		return nil, fmt.Errorf("req image from lastfm: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("req image from lastfm: bad status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func coverPathForPodcast(dbc *db.DB, id int) (string, error) {
	var podcast db.Podcast
	err := dbc.
		First(&podcast, id).
		Error
	if err != nil {
		return "", fmt.Errorf("select podcast: %w", err)
	}
	if podcast.Image == "" {
		return "", errCoverEmpty
	}
	return filepath.Join(podcast.RootDir, podcast.Image), nil
}

func coverPathForPodcastEpisode(dbc *db.DB, id int) (string, error) {
	var pe db.PodcastEpisode
	err := dbc.
		Preload("Podcast").
		First(&pe, id).
		Error
	if err != nil {
		return "", fmt.Errorf("select episode: %w", err)
	}
	if pe.Podcast == nil || pe.Podcast.Image == "" {
		return "", errCoverEmpty
	}
	return filepath.Join(pe.Podcast.RootDir, pe.Podcast.Image), nil
}

func coverPathForTrack(dbc *db.DB, id int) (string, error) {
	var tr db.Track
	err := dbc.
		Preload("Album").
		First(&tr, id).
		Error
	if err != nil {
		return "", fmt.Errorf("select track: %w", err)
	}
	return tr.AbsPath(), nil
}

func coverForTrack(tagReader tags.Reader, absPath string) (io.ReadCloser, error) {
	cover, err := tagReader.ReadCover(absPath)
	if err != nil {
		return nil, fmt.Errorf("read cover: %w", err)
	}
	if len(cover) == 0 {
		return nil, errCoverEmpty
	}

	return io.NopCloser(bytes.NewReader(cover)), nil
}

func coverPathForPlaylist(playlistStore *playlist.Store, userID int, id specid.ID) (string, error) {
	pl, err := playlistStore.Read(playlistIDDecode(id))
	if err != nil {
		return "", fmt.Errorf("read playlist: %w", err)
	}
	if pl.UserID != userID && !pl.IsPublic {
		return "", fmt.Errorf("%w: playlist belongs to another user", errCoverForbidden)
	}
	if pl.CoverPath == "" {
		return "", errCoverEmpty
	}
	return pl.CoverPath, nil
}

func (c *Controller) ServeStream(w http.ResponseWriter, r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	urlPath := r.URL.Path
	id, err := params.GetID("id")
	if err != nil {
		return spec.NewError(10, "please provide an `id` parameter")
	}

	file, err := specidpaths.Locate(c.dbc, id)
	if err != nil {
		return spec.NewError(0, "error looking up id %s: %v", id, err)
	}

	audioFile, ok := file.(db.AudioFile)
	if !ok {
		return spec.NewError(0, "type of id does not contain audio")
	}

	maxBitRate, _ := params.GetInt("maxBitRate")
	format, _ := params.Get("format")
	timeOffset, _ := params.GetInt("timeOffset")
	estimateLength := params.GetOrBool("estimateContentLength", false)

	client, _ := params.Get("c")

	if format == "raw" || urlPath == "/download" {
		log.Printf("serving raw file %q for user %q client %q", audioFile.AudioFilename(), user.Name, client)
		http.ServeFile(w, r, file.AbsPath()) //nolint:gosec // path is from db, populated by scanner
		return nil
	}

	if maxBitRate >= audioFile.AudioBitrate() {
		log.Printf("serving raw file %q for user %q client %q, requested max bitrate %d is greater or equal to %d", audioFile.AudioFilename(), user.Name, client, maxBitRate, audioFile.AudioBitrate())
		http.ServeFile(w, r, file.AbsPath()) //nolint:gosec // path is from db, populated by scanner
		return nil
	}

	profile, clientChose, ok, err := streamBaseProfile(c.dbc, user.ID, client, format, maxBitRate)
	if err != nil {
		return spec.NewError(0, "couldn't pick profile: %v", err)
	}
	if !ok {
		log.Printf("serving raw file %q for user %q client %q, no matching profile for format %q", audioFile.AudioFilename(), user.Name, client, format)
		http.ServeFile(w, r, file.AbsPath()) //nolint:gosec // path is from db, populated by scanner
		return nil
	}

	// maxBitRate is the target when the client picked the profile, otherwise a cap
	if maxBitRate > 0 && (clientChose || int(profile.BitRate()) > maxBitRate) {
		profile = transcode.WithBitrate(profile, transcode.BitRate(maxBitRate))
	}
	if timeOffset > 0 {
		profile = transcode.WithSeek(profile, time.Second*time.Duration(timeOffset))
	}

	w.Header().Set("Content-Type", profile.MIME())

	if ct, ok := c.transcoder.(*transcode.CachingTranscoder); ok {
		path, release, err := ct.CachedPath(profile, file.AbsPath())
		if err != nil {
			return spec.NewError(0, "check transcode cache: %v", err)
		}
		if path != "" {
			defer release()
			log.Printf("serving cached transcode of %q to %q at bitrate %d for user %q client %q", audioFile.AudioFilename(), profile.MIME(), profile.BitRate(), user.Name, client)
			http.ServeFile(w, r, path) //nolint:gosec // path is a cache filename derived from an md5 key
			return nil
		}
	}

	log.Printf("transcoding %q to %q at bitrate %d for user %q client %q", audioFile.AudioFilename(), profile.MIME(), profile.BitRate(), user.Name, client)

	var out io.Writer = w
	if estimateLength {
		if rem := audioFile.AudioLength() - timeOffset; rem > 0 {
			size := transcode.EstimateSize(profile, time.Second*time.Duration(rem))
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			out = &sizedWriter{w: w, size: size}
		}
	}

	if err := c.transcoder.Transcode(r.Context(), profile, file.AbsPath(), out); err != nil && !errors.Is(err, transcode.ErrFFmpegKilled) && !errors.Is(err, context.Canceled) {
		return spec.NewError(0, "error transcoding: %v", err)
	}

	if sw, ok := out.(*sizedWriter); ok {
		if err := sw.pad(); err != nil {
			return spec.NewError(0, "error padding stream: %v", err)
		}
	}

	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

func (c *Controller) ServeGetAvatar(w http.ResponseWriter, r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(params.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	username, err := params.Get("username")
	if err != nil {
		return spec.NewError(10, "please provide an `username` parameter")
	}
	reqUser, err := c.dbc.GetUserByName(username)
	if err != nil {
		return spec.NewError(0, "error finding user: %v", err)
	}
	if reqUser == nil {
		return spec.NewError(70, "couldn't find a user with that name")
	}
	if (user.ID != reqUser.ID) && !user.IsAdmin {
		return spec.NewError(50, "user not admin")
	}
	http.ServeContent(w, r, "", time.Now(), bytes.NewReader(reqUser.Avatar))
	return nil
}

//nolint:gochecknoglobals
var defaultFormat = transcode.Opus

func streamBaseProfile(dbc *db.DB, userID int, client string, format string, maxBitRate int) (transcode.Profile, bool, bool, error) {
	prefName, prefProfile, err := streamGetTranscodePreference(dbc, userID, client)
	if err != nil {
		return transcode.Profile{}, false, false, err
	}

	// per-client override wins if it matches the client's format (or no format was requested)
	if prefName != "" && (format == "" || prefProfile.Suffix() == format) {
		return prefProfile, false, true, nil
	}

	// user configured format defaults. only consulted when the client requested a specific format
	if format != "" {
		var formatPrefs []*db.TranscodeFormatPreference
		if err := dbc.Where("user_id=?", userID).Order("created_at").Find(&formatPrefs).Error; err != nil {
			return transcode.Profile{}, false, false, fmt.Errorf("find format prefs: %w", err)
		}
		for _, fp := range formatPrefs {
			p, found := transcode.UserProfiles[fp.Profile]
			if !found {
				return transcode.Profile{}, false, false, fmt.Errorf("unknown transcode user profile %q", fp.Profile)
			}
			if p.Suffix() == format {
				return p, true, true, nil
			}
		}

		// hardcoded fallback for formats the user didn't configure
		defaults := []transcode.Profile{transcode.Opus, transcode.MP3}
		for _, p := range defaults {
			if p.Suffix() == format {
				return p, true, true, nil
			}
		}
	}

	if maxBitRate > 0 {
		return defaultFormat, true, true, nil
	}

	return transcode.Profile{}, false, false, nil
}

func streamGetTranscodePreference(dbc *db.DB, userID int, client string) (string, transcode.Profile, error) {
	var pref db.TranscodePreference
	err := dbc.
		Where("user_id=?", userID).
		Where("client COLLATE NOCASE IN (?)", []string{"*", client}).
		Order("client DESC"). // ensure "*" is last if it's there
		First(&pref).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", transcode.Profile{}, nil
	}
	if err != nil {
		return "", transcode.Profile{}, fmt.Errorf("find transcode preference: %w", err)
	}
	profile, ok := transcode.UserProfiles[pref.Profile]
	if !ok {
		return "", transcode.Profile{}, fmt.Errorf("unknown transcode user profile %q", pref.Profile)
	}
	return pref.Profile, profile, nil
}

func streamGetTranscodeMeta(dbc *db.DB, userID int, client string) spec.TranscodeMeta {
	prefName, profile, err := streamGetTranscodePreference(dbc, userID, client)
	if err != nil || prefName == "" {
		return spec.TranscodeMeta{}
	}
	return spec.TranscodeMeta{
		TranscodedContentType: profile.MIME(),
		TranscodedSuffix:      profile.Suffix(),
	}
}

type sizedWriter struct {
	w       io.Writer
	size    int64
	written int64
}

func (sw *sizedWriter) Write(p []byte) (int, error) {
	keep := p
	if rem := sw.size - sw.written; int64(len(keep)) > rem {
		keep = keep[:max(rem, 0)]
	}
	n, err := sw.w.Write(keep)
	sw.written += int64(n)
	if err != nil {
		return n, err
	}
	return len(p), nil
}

func (sw *sizedWriter) pad() error {
	if sw.written >= sw.size {
		return nil
	}
	_, err := io.CopyN(sw.w, zeroReader{}, sw.size-sw.written)
	return err
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

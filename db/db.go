package db

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/araddon/dateparse"
	"github.com/jinzhu/gorm"

	// TODO: remove this dep
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
)

type DB struct {
	*gorm.DB
}

//nolint:gochecknoinits
func init() {
	// gorm binds a variable per parent row when preloading, so big lists hit SQLite's limit. preload in chunks instead
	// TODO: remove once we're off gorm v1's preloading, eg. for batched loading, gorm v2, or no gorm at all
	const chunkSize = 5000
	preload := gorm.DefaultCallback.Query().Get("gorm:preload")
	gorm.DefaultCallback.Query().Replace("gorm:preload", func(scope *gorm.Scope) {
		rows := scope.IndirectValue()
		if rows.Kind() != reflect.Slice || rows.Len() <= chunkSize {
			preload(scope)
			return
		}
		all := scope.Value
		defer func() { scope.Value = all }()
		for i := 0; i < rows.Len() && !scope.HasError(); i += chunkSize {
			chunk := reflect.New(rows.Type())
			chunk.Elem().Set(rows.Slice(i, min(i+chunkSize, rows.Len())))
			scope.Value = chunk.Interface()
			preload(scope)
		}
	})
}

func New(path string, opts url.Values, logQueries bool) (*DB, error) {
	u := url.URL{
		Scheme:   "file",
		Opaque:   path,
		RawQuery: opts.Encode(),
	}

	db, err := gorm.Open("sqlite3", u.String())
	if err != nil {
		return nil, fmt.Errorf("with gorm: %w", err)
	}

	db.SetLogger(queryLogger{log.New(os.Stdout, "", log.LstdFlags)})
	if logQueries {
		db.LogMode(true)
	}

	db.DB().SetMaxOpenConns(4)

	return &DB{DB: db}, nil
}

func NewMock(opts url.Values) (*DB, error) {
	d, err := New(":memory:", opts, false)
	if err != nil {
		return nil, err
	}
	// in-memory databases can't be shared across multiple connections
	d.DB.DB().SetMaxOpenConns(1)

	// gorm caches model structs globally and fills them in after caching, so let one migration fill the cache before parallel tests read it
	mockMigrateOnce.Do(func() { _ = d.Migrate(MigrationContext{}) })
	if err := d.Migrate(MigrationContext{}); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return d, nil
}

//nolint:gochecknoglobals
var mockMigrateOnce sync.Once

func (db *DB) InsertBulkLeftMany(table string, head []string, left int, col []int) error {
	rows := make([][]any, len(col))
	for i, c := range col {
		rows[i] = []any{c}
	}
	return db.InsertBulkLeftManyRows(table, head, left, rows)
}

func (db *DB) InsertBulkLeftManyRows(table string, head []string, left int, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	tail := len(head) - 1
	placeholder := "(?" + strings.Repeat(", ?", tail) + ")"

	placeholders := make([]string, len(rows))
	values := make([]any, 0, len(rows)*len(head))
	for i, r := range rows {
		if len(r) != tail {
			return fmt.Errorf("row %d has %d values, expected %d", i, len(r), tail)
		}
		placeholders[i] = placeholder
		values = append(values, left)
		values = append(values, r...)
	}
	q := fmt.Sprintf("INSERT OR IGNORE INTO %q (%s) VALUES %s",
		table,
		strings.Join(head, ", "),
		strings.Join(placeholders, ", "),
	)
	return db.Exec(q, values...).Error
}

type Stats struct {
	Folders, Albums, Artists, AlbumArtists, Tracks, InternetRadioStations, Podcasts uint
}

func (db *DB) Stats() (Stats, error) {
	var stats Stats
	for _, q := range []*gorm.DB{
		db.Model(Album{}).Count(&stats.Folders),
		db.Model(AlbumCredit{}).Where("role=?", RoleAlbumArtist).Group("album_id").Count(&stats.Albums),
		db.Model(TrackCredit{}).Where("role=?", RoleArtist).Group("artist_id").Count(&stats.Artists),
		db.Model(AlbumCredit{}).Where("role=?", RoleAlbumArtist).Group("artist_id").Count(&stats.AlbumArtists),
		db.Model(Track{}).Count(&stats.Tracks),
		db.Model(InternetRadioStation{}).Count(&stats.InternetRadioStations),
		db.Model(Podcast{}).Count(&stats.Podcasts),
	} {
		if err := q.Error; err != nil {
			return Stats{}, fmt.Errorf("count stats: %w", err)
		}
	}
	return stats, nil
}

// GetUserByID returns nil if no user matches the id.
func (db *DB) GetUserByID(id int) (*User, error) {
	var user User
	err := db.
		Where("id=?", id).
		First(&user).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// GetUserByName returns nil if no user matches the name.
func (db *DB) GetUserByName(name string) (*User, error) {
	var user User
	err := db.
		Where("name=?", name).
		First(&user).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (db *DB) CreateAPIKey(userID int, name string) (string, error) {
	key := rand.Text()
	record := APIKey{UserID: userID, Name: name, Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(key)))}
	if err := db.Create(&record).Error; err != nil {
		return "", err
	}
	return key, nil
}

// GetUserByAPIKey returns nil if the key is invalid or revoked.
func (db *DB) GetUserByAPIKey(key string) (*User, error) {
	var user User
	err := db.
		Joins("JOIN api_keys ON api_keys.user_id=users.id").
		Where("api_keys.hash=?", fmt.Sprintf("%x", sha256.Sum256([]byte(key)))).
		First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (db *DB) Begin() *DB {
	return &DB{DB: db.DB.Begin()}
}

func (db *DB) Transaction(cb func(*DB) error) error {
	return db.DB.Transaction(func(tx *gorm.DB) error {
		return cb(&DB{DB: tx})
	})
}

func (db *DB) TransactionChunked(data []int64, cb func(*DB, []int64) error) error {
	if len(data) == 0 {
		return nil
	}
	// https://sqlite.org/limits.html
	const size = 999
	for i := 0; i < len(data); i += size {
		end := min(i+size, len(data))
		if err := db.Transaction(func(tx *DB) error {
			return cb(tx, data[i:end])
		}); err != nil {
			return err
		}
	}
	return nil
}

type SettingKey string

const (
	LastFMAPIKey   SettingKey = "lastfm_api_key" //nolint:gosec
	LastFMSecret   SettingKey = "lastfm_secret"
	LastFMLanguage SettingKey = "lastfm_language"
	LastScanTime   SettingKey = "last_scan_time"
)

func (db *DB) GetSetting(key SettingKey) (string, error) {
	var setting Setting
	if err := db.Where("key=?", key).First(&setting).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	return setting.Value, nil
}

func (db *DB) SetSetting(key SettingKey, value string) error {
	return db.
		Where("key=?", key).
		Assign(map[string]any{"key": key, "value": value}).
		FirstOrCreate(&Setting{}).
		Error
}

type Artist struct {
	ID            int    `gorm:"primary_key"`
	Name          string `gorm:"not null; index"`
	NameUDec      string `sql:"default: null"`
	MusicBrainzID string `sql:"default: ''" gorm:"not null"`
	ArtistStar    *ArtistStar
	ArtistRating  *ArtistRating
	Info          *ArtistInfo `gorm:"foreignkey:id"`
}

func (a *Artist) SID() *specid.ID {
	return &specid.ID{Type: specid.Artist, Value: a.ID}
}

func (a *Artist) IndexName() string {
	if len(a.NameUDec) > 0 {
		return a.NameUDec
	}
	return a.Name
}

type Genre struct {
	ID   int    `gorm:"primary_key"`
	Name string `gorm:"not null; unique_index"`
}

// AudioFile is used to avoid some duplication in handlers_raw.go
// between Track and Podcast
type AudioFile interface {
	SID() *specid.ID
	Ext() string
	MIME() string
	AbsPath() string
	AudioFilename() string
	AudioBitrate() int
	AudioLength() int
	AudioCodec() string
	AudioContainer() string
	AudioChannels() int
	AudioSampleRate() int
	AudioBitDepth() int
}

type Track struct {
	ID                   int `gorm:"primary_key"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
	Filename             string `gorm:"not null; unique_index:idx_folder_filename" sql:"default: null"`
	FilenameUDec         string `sql:"default: null"`
	Album                *Album
	AlbumID              int            `gorm:"not null; unique_index:idx_folder_filename" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	Credits              []*TrackCredit `gorm:"foreignkey:track_id"`
	Genres               []*Genre       `gorm:"many2many:track_genres"`
	ISRCs                []*TrackISRC   `gorm:"foreignkey:track_id"`
	Size                 int            `sql:"default: null"`
	Length               int            `sql:"default: null"`
	Bitrate              int            `sql:"default: null"`
	Channels             int            `sql:"default: null"`
	SampleRate           int            `sql:"default: null"`
	BitDepth             int            `sql:"default: null"`
	Codec                string         `sql:"default: null"`
	Container            string         `sql:"default: null"`
	TagTitle             string         `sql:"default: null"`
	TagTitleUDec         string         `sql:"default: null"`
	TagTrackArtist       string         `sql:"default: null"`
	TagTrackArtistCredit string         `sql:"default: null"` // set when ARTIST_CREDIT differs from ARTIST
	TagComposer          string         `sql:"default: null"`
	TagComposerCredit    string         `sql:"default: null"` // set when COMPOSER_CREDIT differs from COMPOSER
	TagTrackNumber       int            `sql:"default: null"`
	TagDiscNumber        int            `sql:"default: null"`
	TagBrainzID          string         `sql:"default: null"`
	TagLyrics            string         `sql:"default: null"`
	TagYear              int            `sql:"default: null"`

	ReplayGainTrackGain float32
	ReplayGainTrackPeak float32
	ReplayGainAlbumGain float32
	ReplayGainAlbumPeak float32

	HasEmbeddedCover bool

	TrackStar   *TrackStar
	TrackRating *TrackRating
	Play        *TrackPlay
}

func (t *Track) AudioLength() int       { return t.Length }
func (t *Track) AudioBitrate() int      { return t.Bitrate }
func (t *Track) AudioCodec() string     { return t.Codec }
func (t *Track) AudioContainer() string { return t.Container }
func (t *Track) AudioChannels() int     { return t.Channels }
func (t *Track) AudioSampleRate() int   { return t.SampleRate }
func (t *Track) AudioBitDepth() int     { return t.BitDepth }

func (t *Track) SID() *specid.ID {
	return &specid.ID{Type: specid.Track, Value: t.ID}
}

func (t *Track) AlbumSID() *specid.ID {
	return &specid.ID{Type: specid.Album, Value: t.AlbumID}
}

func (t *Track) Ext() string {
	return filepath.Ext(t.Filename)
}

func (t *Track) AudioFilename() string {
	return t.Filename
}

func (t *Track) MIME() string {
	return mime.TypeByExtension(filepath.Ext(t.Filename))
}

func (t *Track) AbsPath() string {
	if t.Album == nil {
		return ""
	}
	return filepath.Join(
		t.Album.RootDir,
		t.Album.LeftPath,
		t.Album.RightPath,
		t.Filename,
	)
}

func (t *Track) RelPath() string {
	if t.Album == nil {
		return ""
	}
	return filepath.Join(
		t.Album.LeftPath,
		t.Album.RightPath,
		t.Filename,
	)
}

type User struct {
	ID                int `gorm:"primary_key"`
	CreatedAt         time.Time
	Name              string `gorm:"not null; unique_index" sql:"default: null"`
	Password          string `gorm:"not null" sql:"default: null" json:"-"`
	LastFMSession     string `sql:"default: null" json:"-"`
	ListenBrainzURL   string `sql:"default: null" json:"-"`
	ListenBrainzToken string `sql:"default: null" json:"-"`
	IsAdmin           bool   `sql:"default: null"`
	Avatar            []byte `sql:"default: null"`
}

type APIKey struct {
	ID        int `gorm:"primary_key"`
	CreatedAt time.Time
	UserID    int    `gorm:"not null; index" sql:"type:int REFERENCES users(id) ON DELETE CASCADE"`
	Name      string `gorm:"not null"`
	Hash      string `gorm:"not null; unique_index" json:"-"`
}

type Setting struct {
	Key   SettingKey `gorm:"not null; primary_key; auto_increment:false" sql:"default: null"`
	Value string     `sql:"default: null"`
}

type TrackPlay struct {
	ID      int `gorm:"primary_key"`
	User    *User
	UserID  int `gorm:"not null; unique_index:idx_track_plays_track_user" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	Track   *Track
	TrackID int       `gorm:"not null; unique_index:idx_track_plays_track_user" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
	Time    time.Time `sql:"default: null"`
	Count   float64   // fractional after migration; integer increments at runtime
	Length  int
}

type Album struct {
	ID                   int `gorm:"primary_key"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
	ModifiedAt           time.Time
	LeftPath             string `gorm:"unique_index:idx_album_abs_path"`
	RightPath            string `gorm:"not null; unique_index:idx_album_abs_path" sql:"default: null"`
	RightPathUDec        string `sql:"default: null"`
	Parent               *Album
	ParentID             int            `sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	RootDir              string         `gorm:"unique_index:idx_album_abs_path" sql:"default: null"`
	Genres               []*Genre       `gorm:"many2many:album_genres"`
	Cover                string         `sql:"default: null"`
	EmbeddedCoverTrackID *int           `sql:"default: null; type:int REFERENCES tracks(id) ON DELETE SET NULL"`
	Credits              []*AlbumCredit `gorm:"foreignkey:album_id"`
	TagTitle             string         `sql:"default: null"`
	TagAlbumArtist       string         // display purposes only
	TagAlbumArtistCredit string         `sql:"default: null"` // set when ALBUMARTIST_CREDIT differs from ALBUMARTIST
	TagTitleUDec         string         `sql:"default: null"`
	TagBrainzID          string         `sql:"default: null"`
	TagYear              int            `sql:"default: null"`
	TagCompilation       bool           `sql:"default: null"`
	TagReleaseType       string         `sql:"default: null"`
	TagVersion           string         `sql:"default: null"`
	Labels               []*AlbumLabel  `gorm:"foreignkey:album_id"`
	Tracks               []*Track
	AlbumStar            *AlbumStar
	AlbumRating          *AlbumRating
	DiscTitles           []*AlbumDiscTitle
}

func (a *Album) SID() *specid.ID {
	return &specid.ID{Type: specid.Album, Value: a.ID}
}

func (a *Album) ParentSID() *specid.ID {
	return &specid.ID{Type: specid.Album, Value: a.ParentID}
}

func (a *Album) EmbeddedCoverTrackSID() *specid.ID {
	return &specid.ID{Type: specid.Track, Value: *a.EmbeddedCoverTrackID}
}

func (a *Album) IndexRightPath() string {
	if len(a.RightPathUDec) > 0 {
		return a.RightPathUDec
	}
	return a.RightPath
}

type PlayQueue struct {
	ID        int `gorm:"primary_key"`
	CreatedAt time.Time
	UpdatedAt time.Time
	User      *User
	UserID    int `sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	Current   string
	Position  int
	ChangedBy string
	Items     string
}

func (p *PlayQueue) CurrentSID() *specid.ID {
	id, _ := specid.New(p.Current)
	return &id
}

func (p *PlayQueue) GetItems() []specid.ID {
	return splitIDs(p.Items, ",")
}

func (p *PlayQueue) SetItems(items []specid.ID) {
	p.Items = join(items, ",")
}

type TranscodePreference struct {
	UserID  int    `gorm:"not null; unique_index:idx_user_id_client" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	Client  string `gorm:"not null; unique_index:idx_user_id_client" sql:"default: null"`
	Profile string `gorm:"not null" sql:"default: null"`
}

type TranscodeFormatPreference struct {
	UserID    int    `gorm:"not null; unique_index:idx_user_id_profile" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	Profile   string `gorm:"not null; unique_index:idx_user_id_profile" sql:"default: null"`
	CreatedAt time.Time
}

type AlbumCredit struct {
	AlbumID    int    `gorm:"not null; unique_index:idx_album_credit" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	ArtistID   int    `gorm:"not null; unique_index:idx_album_credit; index:idx_album_credits_artist_role" sql:"default: null; type:int REFERENCES artists(id) ON DELETE CASCADE"`
	Role       string `gorm:"not null; unique_index:idx_album_credit; index:idx_album_credits_artist_role" sql:"default: null"`
	CreditedAs string `sql:"default: null"`
	Artist     *Artist
}

type TrackCredit struct {
	TrackID    int    `gorm:"not null; unique_index:idx_track_credit" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
	ArtistID   int    `gorm:"not null; unique_index:idx_track_credit; index:idx_track_credits_artist_role" sql:"default: null; type:int REFERENCES artists(id) ON DELETE CASCADE"`
	Role       string `gorm:"not null; unique_index:idx_track_credit; index:idx_track_credits_artist_role" sql:"default: null"`
	CreditedAs string `sql:"default: null"`
	Artist     *Artist
}

const (
	RoleAlbumArtist = "albumartist"
	RoleArtist      = "artist"
	RoleComposer    = "composer"
	RoleLyricist    = "lyricist"
	RoleRemixer     = "remixer"
	RoleConductor   = "conductor"
	RoleProducer    = "producer"
	RoleArranger    = "arranger"
)

type TrackGenre struct {
	TrackID   int  `gorm:"not null; unique_index:idx_track_id_genre_id" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
	GenreID   int  `gorm:"not null; unique_index:idx_track_id_genre_id" sql:"default: null; type:int REFERENCES genres(id) ON DELETE CASCADE"`
	Inherited bool `gorm:"not null; default:false"`
}

type TrackISRC struct {
	ISRC    string `gorm:"not null; unique_index:idx_isrc_track" sql:"default: null;"`
	TrackID int    `gorm:"not null; unique_index:idx_isrc_track" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
}

type AlbumLabel struct {
	AlbumID int    `gorm:"not null; unique_index:idx_album_label" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	Label   string `gorm:"not null; unique_index:idx_album_label; index:idx_album_labels_label" sql:"default: null"`
}

type AlbumGenre struct {
	AlbumID   int  `gorm:"not null; unique_index:idx_album_id_genre_id" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	GenreID   int  `gorm:"not null; unique_index:idx_album_id_genre_id" sql:"default: null; type:int REFERENCES genres(id) ON DELETE CASCADE"`
	Inherited bool `gorm:"not null; default:false"`
}

type AlbumDiscTitle struct {
	AlbumID    int    `gorm:"not null; unique_index:idx_album_disc" sql:"type:int REFERENCES albums(id) ON DELETE CASCADE"`
	DiscNumber int    `gorm:"not null; unique_index:idx_album_disc"`
	Title      string `gorm:"not null"`
}

type AlbumStar struct {
	UserID   int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	AlbumID  int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	StarDate time.Time
}

type AlbumRating struct {
	UserID  int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	AlbumID int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES albums(id) ON DELETE CASCADE"`
	Rating  int `gorm:"not null; check:(rating >= 1 AND rating <= 5)"`
}

type ArtistStar struct {
	UserID   int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	ArtistID int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES artists(id) ON DELETE CASCADE"`
	StarDate time.Time
}

type ArtistRating struct {
	UserID   int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	ArtistID int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES artists(id) ON DELETE CASCADE"`
	Rating   int `gorm:"not null; check:(rating >= 1 AND rating <= 5)"`
}

type TrackStar struct {
	UserID   int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	TrackID  int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
	StarDate time.Time
}

type TrackRating struct {
	UserID  int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	TrackID int `gorm:"primary_key; not null" sql:"default: null; type:int REFERENCES tracks(id) ON DELETE CASCADE"`
	Rating  int `gorm:"not null; check:(rating >= 1 AND rating <= 5)"`
}

type PodcastAutoDownload string

const (
	PodcastAutoDownloadLatest PodcastAutoDownload = "latest"
	PodcastAutoDownloadNone   PodcastAutoDownload = "none"
)

type Podcast struct {
	ID           int `gorm:"primary_key"`
	UpdatedAt    time.Time
	ModifiedAt   time.Time
	URL          string
	Title        string
	Description  string
	ImageURL     string
	Image        string
	Error        string
	Episodes     []*PodcastEpisode
	AutoDownload PodcastAutoDownload
	RootDir      string
	Author       string
}

func (p *Podcast) SID() *specid.ID {
	return &specid.ID{Type: specid.Podcast, Value: p.ID}
}

type PodcastEpisodeStatus string

const (
	PodcastEpisodeStatusDownloading PodcastEpisodeStatus = "downloading"
	PodcastEpisodeStatusSkipped     PodcastEpisodeStatus = "skipped"
	PodcastEpisodeStatusDeleted     PodcastEpisodeStatus = "deleted"
	PodcastEpisodeStatusCompleted   PodcastEpisodeStatus = "completed"
	PodcastEpisodeStatusError       PodcastEpisodeStatus = "error"
)

type PodcastEpisode struct {
	ID          int `gorm:"primary_key"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ModifiedAt  time.Time
	PodcastID   int    `gorm:"not null" sql:"default: null; type:int REFERENCES podcasts(id) ON DELETE CASCADE"`
	GUID        string `gorm:"index"`
	Title       string
	Description string
	PublishDate *time.Time
	AudioURL    string
	Bitrate     int
	Length      int
	Channels    int    `sql:"default: null"`
	SampleRate  int    `sql:"default: null"`
	BitDepth    int    `sql:"default: null"`
	Codec       string `sql:"default: null"`
	Container   string `sql:"default: null"`
	Size        int
	Filename    string
	Status      PodcastEpisodeStatus
	Error       string
	Podcast     *Podcast
	Artist      string
	Album       string
}

func (pe *PodcastEpisode) AudioLength() int       { return pe.Length }
func (pe *PodcastEpisode) AudioBitrate() int      { return pe.Bitrate }
func (pe *PodcastEpisode) AudioCodec() string     { return pe.Codec }
func (pe *PodcastEpisode) AudioContainer() string { return pe.Container }
func (pe *PodcastEpisode) AudioChannels() int     { return pe.Channels }
func (pe *PodcastEpisode) AudioSampleRate() int   { return pe.SampleRate }
func (pe *PodcastEpisode) AudioBitDepth() int     { return pe.BitDepth }

func (pe *PodcastEpisode) SID() *specid.ID {
	return &specid.ID{Type: specid.PodcastEpisode, Value: pe.ID}
}

func (pe *PodcastEpisode) PodcastSID() *specid.ID {
	return &specid.ID{Type: specid.Podcast, Value: pe.PodcastID}
}

func (pe *PodcastEpisode) AudioFilename() string {
	return pe.Filename
}

func (pe *PodcastEpisode) Ext() string {
	return filepath.Ext(pe.Filename)
}

func (pe *PodcastEpisode) MIME() string {
	return mime.TypeByExtension(filepath.Ext(pe.Filename))
}

func (pe *PodcastEpisode) AbsPath() string {
	if pe.Podcast == nil || pe.Podcast.RootDir == "" {
		return ""
	}
	return filepath.Join(pe.Podcast.RootDir, pe.Filename)
}

type BookmarkEntry string

const (
	BookmarkEntryTrack          BookmarkEntry = "tr"
	BookmarkEntryPodcastEpisode BookmarkEntry = "pe"
)

type Bookmark struct {
	ID          int `gorm:"primary_key"`
	User        *User
	UserID      int `sql:"default: null; type:int REFERENCES users(id) ON DELETE CASCADE"`
	Position    int
	Comment     string
	EntryIDType BookmarkEntry
	EntryID     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type InternetRadioStation struct {
	ID          int `gorm:"primary_key"`
	StreamURL   string
	Name        string
	HomepageURL string
}

func (ir *InternetRadioStation) SID() *specid.ID {
	return &specid.ID{Type: specid.InternetRadioStation, Value: ir.ID}
}

func (ir *InternetRadioStation) AbsPath() string {
	return ir.StreamURL
}

type ArtistInfo struct {
	ID                        int `gorm:"primary_key" sql:"type:int REFERENCES artists(id) ON DELETE CASCADE"`
	CreatedAt                 time.Time
	UpdatedAt                 time.Time `gorm:"index"`
	LastFMURL                 string
	LastFMSimilarArtists      string
	LastFMTopTracks           string
	LastFMBiography           string
	MusicBrainzID             string
	MusicBrainzType           string
	MusicBrainzDisambiguation string
	MusicBrainzArea           string
	MusicBrainzBeginDate      string
	MusicBrainzEndDate        string
	MusicBrainzRelatedArtists string
	ImageURL                  string
}

func (p *ArtistInfo) GetLastFMSimilarArtists() []string { return splitList(p.LastFMSimilarArtists) }
func (p *ArtistInfo) SetLastFMSimilarArtists(items []string) {
	p.LastFMSimilarArtists = strings.Join(items, ";")
}

func (p *ArtistInfo) GetMusicBrainzRelatedArtists() []string {
	return splitList(p.MusicBrainzRelatedArtists)
}
func (p *ArtistInfo) SetMusicBrainzRelatedArtists(items []string) {
	p.MusicBrainzRelatedArtists = strings.Join(items, ";")
}

func (p *ArtistInfo) GetLastFMTopTracks() []string { return splitList(p.LastFMTopTracks) }
func (p *ArtistInfo) SetLastFMTopTracks(items []string) {
	p.LastFMTopTracks = strings.Join(items, ";")
}

type AlbumInfo struct {
	ID                        int `gorm:"primary_key" sql:"type:int REFERENCES albums(id) ON DELETE CASCADE"`
	CreatedAt                 time.Time
	UpdatedAt                 time.Time `gorm:"index"`
	LastFMNotes               string
	LastFMURL                 string
	MusicBrainzID             string
	MusicBrainzDisambiguation string
}

// ScanTime scans time columns computed from SQL expressions like max(...), which have no
// declared type, so drivers return them as raw text instead of converting to time.Time.
type ScanTime struct {
	time.Time
}

func (st *ScanTime) Scan(value any) error {
	switch v := value.(type) {
	case nil:
		return nil
	case time.Time:
		st.Time = v
	case []byte:
		t, err := dateparse.ParseAny(string(v))
		if err != nil {
			return fmt.Errorf("parse time %q: %w", v, err)
		}
		st.Time = t
	case string:
		t, err := dateparse.ParseAny(v)
		if err != nil {
			return fmt.Errorf("parse time %q: %w", v, err)
		}
		st.Time = t
	default:
		return fmt.Errorf("unsupported time type %T", value)
	}
	return nil
}

func splitIDs(in, sep string) []specid.ID {
	if in == "" {
		return []specid.ID{}
	}
	parts := strings.Split(in, sep)
	ret := make([]specid.ID, 0, len(parts))
	for _, p := range parts {
		id, _ := specid.New(p)
		ret = append(ret, id)
	}
	return ret
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ";")
}

func join[T fmt.Stringer](in []T, sep string) string {
	if in == nil {
		return ""
	}
	strs := make([]string, 0, len(in))
	for _, id := range in {
		strs = append(strs, id.String())
	}
	return strings.Join(strs, sep)
}

type queryLogger struct{ *log.Logger }

func (l queryLogger) Print(values ...any) {
	if len(values) < 4 || values[0] != "sql" {
		return
	}
	dur, _ := values[2].(time.Duration)
	sql, _ := values[3].(string)
	l.Printf("query %s %q", dur, sql)
}

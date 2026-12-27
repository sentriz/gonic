//nolint:goconst
package spec

import (
	"strings"

	"github.com/jinzhu/gorm"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
)

// Warm avoids a gorm v1 race that can poison the ModelStruct cache for these
// embedded types under concurrent first-time access.
func Warm(dbc *gorm.DB) {
	for _, v := range []any{&ArtistRow{}, &AlbumRow{}, &TrackRow{}, &GenreRow{}} {
		dbc.NewScope(v).GetModelStruct()
	}
}

// Artist

type ArtistRow struct {
	db.Artist
	AlbumCount    int
	Roles         string
	AverageRating float64
	CoverID       string
}

func (ArtistRow) TableName() string { return "artists" }

func (a *ArtistRow) GetRoles() []string {
	if a.Roles == "" {
		return nil
	}
	return strings.Split(a.Roles, ",")
}

func (a *ArtistRow) GetCoverID() *specid.ID {
	id, err := specid.New(a.CoverID)
	if err != nil {
		return nil
	}
	return &id
}

const artistAverageRatingColumn = `(SELECT cast(coalesce(avg(rating), 0)*100 AS INT)/100.0 FROM artist_ratings WHERE artist_id=artists.id) average_rating`

const artistRolesColumn = `(
	SELECT GROUP_CONCAT(role) FROM (
		SELECT role FROM album_credits WHERE artist_id=artists.id
		UNION
		SELECT role FROM track_credits WHERE artist_id=artists.id
	)
) roles`

// albumCoverIDExpr prefers the cover file over the embedded cover, like the album constructors.
// It's NULL if the album has neither
const albumCoverIDExpr = `CASE WHEN albums.cover<>'' THEN 'al-' || albums.id ELSE 'tr-' || albums.embedded_cover_track_id END`

// cover_id is a fallback cover for artists with no lastfm image: prefer their most recent
// album-artist album that has a cover, else any album they're credited on. the album-artist arm
// short-circuits the coalesce so it stays cheap for the (album-artist only) browse lists
const artistCoverIDColumn = `coalesce(
	(SELECT ` + albumCoverIDExpr + ` FROM albums
		JOIN album_credits ON album_credits.album_id=albums.id
		WHERE album_credits.artist_id=artists.id AND album_credits.role='albumartist' AND ` + albumCoverIDExpr + ` IS NOT NULL
		ORDER BY albums.tag_year DESC, albums.id
		LIMIT 1),
	(SELECT ` + albumCoverIDExpr + ` FROM albums WHERE ` + albumCoverIDExpr + ` IS NOT NULL AND albums.id IN (
		SELECT album_id FROM album_credits WHERE artist_id=artists.id
		UNION
		SELECT tracks.album_id FROM track_credits
			JOIN tracks ON tracks.id=track_credits.track_id
			WHERE track_credits.artist_id=artists.id
	)
	ORDER BY albums.tag_year DESC, albums.id
	LIMIT 1)
) cover_id`

func ArtistWithRoles(q *gorm.DB) *gorm.DB {
	return q.Select([]string{"artists.*", artistAverageRatingColumn, artistRolesColumn, artistCoverIDColumn})
}

func ArtistWithRolesAndAlbumCount(q *gorm.DB) *gorm.DB {
	return q.
		Select([]string{"artists.*", "count(album_credits.album_id) album_count", artistAverageRatingColumn, artistRolesColumn, artistCoverIDColumn}).
		Group("artists.id")
}

func ArtistWithUserData(userID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.
			Preload("ArtistStar", "user_id=?", userID).
			Preload("ArtistRating", "user_id=?", userID)
	}
}

// Album

type AlbumRow struct {
	db.Album
	ChildCount    int
	Duration      int
	PlayCount     float64
	PlayTime      db.ScanTime
	AverageRating float64
}

func (AlbumRow) TableName() string { return "albums" }

const albumAverageRatingColumn = `(SELECT cast(coalesce(avg(rating), 0)*100 AS INT)/100.0 FROM album_ratings WHERE album_id=albums.id) average_rating`

const albumChildCountColumn = `(SELECT count(1) FROM tracks WHERE tracks.album_id=albums.id) child_count`
const albumDurationColumn = `(SELECT coalesce(sum(tracks.length), 0) FROM tracks WHERE tracks.album_id=albums.id) duration`

const albumPlayCountColumn = `(SELECT coalesce(sum(track_plays.count), 0) FROM tracks
	CROSS JOIN track_plays ON track_plays.track_id=tracks.id
	WHERE track_plays.user_id=? AND tracks.album_id=albums.id) play_count`
const albumPlayLengthColumn = `(SELECT sum(track_plays.length) FROM tracks
	CROSS JOIN track_plays ON track_plays.track_id=tracks.id
	WHERE track_plays.user_id=? AND tracks.album_id=albums.id) play_length`
const albumPlayTimeColumn = `(SELECT max(track_plays.time) FROM tracks
	CROSS JOIN track_plays ON track_plays.track_id=tracks.id
	WHERE track_plays.user_id=? AND tracks.album_id=albums.id) play_time`

func AlbumWithUserPlay(userID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.Select([]string{
			"albums.*",
			albumChildCountColumn,
			albumDurationColumn,
			albumPlayCountColumn,
			albumPlayLengthColumn,
			albumPlayTimeColumn,
			albumAverageRatingColumn,
		}, userID, userID, userID)
	}
}

func AlbumWithChildAlbumCounts(q *gorm.DB) *gorm.DB {
	return q.
		Select([]string{"albums.*", "count(sub.id) child_count", albumAverageRatingColumn}).
		Joins("LEFT JOIN albums sub ON albums.id=sub.parent_id").
		Group("albums.id")
}

func AlbumWithAlbumArtistCredits(q *gorm.DB) *gorm.DB {
	return q.Preload("Credits", func(q *gorm.DB) *gorm.DB {
		return q.Where("role=?", db.RoleAlbumArtist).Preload("Artist")
	})
}

func AlbumWithUserData(userID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.
			Preload("AlbumStar", "user_id=?", userID).
			Preload("AlbumRating", "user_id=?", userID)
	}
}

// Track

type TrackRow struct {
	db.Track
	AverageRating float64
}

func (TrackRow) TableName() string { return "tracks" }

const trackAverageRatingColumn = `(SELECT cast(coalesce(avg(rating), 0)*100 AS INT)/100.0 FROM track_ratings WHERE track_id=tracks.id) average_rating`

func TrackWithAverageRating(q *gorm.DB) *gorm.DB {
	return q.Select([]string{"tracks.*", trackAverageRatingColumn})
}

func TrackWithArtistCredits(q *gorm.DB) *gorm.DB {
	return q.Preload("Credits", func(q *gorm.DB) *gorm.DB {
		return q.Where("role=?", db.RoleArtist).Preload("Artist")
	})
}

func TrackWithAlbumArtistCredits(q *gorm.DB) *gorm.DB {
	return q.Preload("Album.Credits", func(q *gorm.DB) *gorm.DB {
		return q.Where("role=?", db.RoleAlbumArtist).Preload("Artist")
	})
}

func TrackWithUserData(userID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.
			Preload("TrackStar", "user_id=?", userID).
			Preload("TrackRating", "user_id=?", userID)
	}
}

// Genre

type GenreRow struct {
	db.Genre
	AlbumCount int
	TrackCount int
}

func (GenreRow) TableName() string { return "genres" }

func GenreWithCounts(q *gorm.DB) *gorm.DB {
	return q.Select([]string{
		"genres.*",
		"(SELECT count(1) FROM album_genres WHERE genre_id=genres.id) album_count",
		"(SELECT count(1) FROM track_genres WHERE genre_id=genres.id) track_count",
	}).
		Group("genres.id")
}

// Shared

func WithAlbumRootDir(rootDir string) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		if rootDir == "" {
			return q
		}
		return q.Where("albums.root_dir=?", rootDir)
	}
}

// WithAlbumPlayStats exposes play_count, play_length, and play_time to a grouped query's HAVING
// and ORDER BY. it restricts the query to albums the user has played, and aggregates all of them,
// so it belongs on the paging query of FindAlbumPage and nowhere else.
func WithAlbumPlayStats(userID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.Joins(`JOIN (
			SELECT t.album_id,
				sum(track_plays.count) play_count,
				sum(track_plays.length) play_length,
				max(track_plays.time) play_time
			FROM track_plays
			JOIN tracks t ON t.id=track_plays.track_id
			WHERE track_plays.user_id=?
			GROUP BY t.album_id
		) album_plays ON album_plays.album_id=albums.id`, userID)
	}
}

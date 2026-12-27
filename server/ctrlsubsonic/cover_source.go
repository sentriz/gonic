package ctrlsubsonic

import (
	"cmp"
	"fmt"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
)

// CoverSource decides between cover files and covers embedded in tags
type CoverSource string

const (
	// CoverSourceAuto uses file covers for albums and embedded covers for tracks
	CoverSourceAuto       CoverSource = "auto"
	CoverSourcePreferFile CoverSource = "prefer-file"
	CoverSourcePreferTag  CoverSource = "prefer-tag"
	CoverSourceFile       CoverSource = "file"
	CoverSourceTag        CoverSource = "tag"
)

func (cs CoverSource) String() string { return string(cs) }

func (cs *CoverSource) Set(value string) error {
	switch CoverSource(value) {
	case CoverSourceAuto, CoverSourcePreferFile, CoverSourcePreferTag, CoverSourceFile, CoverSourceTag:
	default:
		return fmt.Errorf(`unknown cover source %q. should be "auto" | "prefer-file" | "prefer-tag" | "file" | "tag"`, value)
	}
	*cs = CoverSource(value)
	return nil
}

// resolve maps an album or track to the ID that holds its cover: an album for a cover file, or a track
// for an embedded cover. other types are their own cover
func (cs CoverSource) resolve(dbc *db.DB, id specid.ID) (specid.ID, error) {
	var coverID *specid.ID
	switch id.Type {
	case specid.Album:
		var album db.Album
		if err := dbc.First(&album, id.Value).Error; err != nil {
			return specid.ID{}, fmt.Errorf("select album: %w", err)
		}
		coverID = cs.albumCoverID(&album)
	case specid.Track:
		var track db.Track
		if err := dbc.Preload("Album").First(&track, id.Value).Error; err != nil {
			return specid.ID{}, fmt.Errorf("select track: %w", err)
		}
		coverID = cs.trackCoverID(&track)
	default:
		return id, nil
	}
	if coverID == nil {
		return specid.ID{}, errCoverEmpty
	}
	return *coverID, nil
}

func (cs CoverSource) albumCoverID(album *db.Album) *specid.ID {
	var file, tag *specid.ID
	if album.Cover != "" {
		file = album.SID()
	}
	if album.EmbeddedCoverTrackID != nil {
		tag = album.EmbeddedCoverTrackSID()
	}

	switch cs {
	case CoverSourceFile:
		return file
	case CoverSourceTag:
		return tag
	case CoverSourcePreferTag:
		return cmp.Or(tag, file)
	default:
		return cmp.Or(file, tag)
	}
}

func (cs CoverSource) trackCoverID(track *db.Track) *specid.ID {
	if cs == CoverSourceFile || !track.HasEmbeddedCover {
		return cs.albumCoverID(track.Album)
	}
	if cs == CoverSourcePreferFile && track.Album.Cover != "" {
		return track.AlbumSID()
	}
	return track.SID()
}

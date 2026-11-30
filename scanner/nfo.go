//nolint:nestif
package scanner

import (
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.senan.xyz/gonic/db"
	"go.senan.xyz/gonic/fileutil"
)

type nfoAlbum struct {
	ArtistIDs      []string `xml:"musicbrainzartistid"`
	AlbumArtistIDs []string `xml:"musicbrainzalbumartistid"`
	ArtistThumb    struct {
		URL          string `xml:"url"`
		RelativePath string `xml:"relativepath"`
		Text         string `xml:",chardata"`
	} `xml:"artistthumb"`
}

func (s *Scanner) scanArtistThumbs() error {
	var albums []db.Album
	if err := s.db.Where("id IN (SELECT album_id FROM tracks)").Order("id").Find(&albums).Error; err != nil {
		return fmt.Errorf("find albums: %w", err)
	}
	covers := map[string]string{}
	var errs []error
	for _, album := range albums {
		path := filepath.Join(album.RootDir, album.LeftPath, album.RightPath, "album.nfo")
		if s.excludePattern != nil && s.excludePattern.MatchString(path) {
			continue
		}
		mbid, imagePath, err := readArtistThumb(path, album.RootDir)
		if err != nil {
			errs = append(errs, fmt.Errorf("read artist thumb %q: %w", path, err))
			continue
		}
		if imagePath != "" && covers[mbid] == "" && (s.excludePattern == nil || !s.excludePattern.MatchString(imagePath)) {
			covers[mbid] = imagePath
		}
	}
	var artists []db.Artist
	if err := s.db.Where("music_brainz_id<>'' OR cover_path<>''").Find(&artists).Error; err != nil {
		return errors.Join(append(errs, fmt.Errorf("find artists: %w", err))...)
	}
	err := s.db.Transaction(func(tx *db.DB) error {
		for _, artist := range artists {
			coverPath := covers[artist.MusicBrainzID]
			if artist.CoverPath == coverPath {
				continue
			}
			if err := tx.Model(&artist).UpdateColumn("cover_path", coverPath).Error; err != nil {
				return fmt.Errorf("save artist cover: %w", err)
			}
		}
		return nil
	})
	return errors.Join(append(errs, err)...)
}

func readArtistThumb(path, musicRoot string) (mbid string, imagePath string, err error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	var doc struct {
		XMLName xml.Name
		nfoAlbum
		Album nfoAlbum `xml:"media>album"`
	}
	if err = xml.NewDecoder(fileutil.StripBOM(f)).Decode(&doc); err != nil {
		return "", "", err
	}
	album := doc.Album
	if doc.XMLName.Local == "album" {
		album = doc.nfoAlbum
	}

	imagePath = strings.TrimSpace(album.ArtistThumb.RelativePath)
	if imagePath == "" {
		ref := strings.TrimSpace(album.ArtistThumb.URL)
		if ref == "" {
			if ref = strings.TrimSpace(album.ArtistThumb.Text); ref == "" {
				return "", "", nil
			}
		}
		u, err := url.Parse(ref)
		if err != nil {
			return "", "", fmt.Errorf("parse artwork URL: %w", err)
		}
		if u.Scheme != "" && u.Scheme != "file" {
			return "", "", nil
		}
		imagePath = u.Path
	}

	ids := album.AlbumArtistIDs
	if len(ids) == 0 {
		ids = album.ArtistIDs
	}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if mbid != "" && mbid != id {
			return "", "", fmt.Errorf("artist thumb has multiple MusicBrainz artist IDs")
		}
		mbid = id
	}
	if mbid == "" {
		return "", "", nil
	}

	imagePath = filepath.FromSlash(imagePath)
	if !filepath.IsAbs(imagePath) {
		imagePath = filepath.Join(filepath.Dir(path), imagePath)
	}
	imagePath, err = filepath.EvalSymlinks(imagePath)
	if err != nil {
		return "", "", fmt.Errorf("resolve artwork: %w", err)
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", "", fmt.Errorf("resolve NFO directory: %w", err)
	}
	if !fileutil.HasPrefix(imagePath, root) {
		root, err = filepath.EvalSymlinks(musicRoot)
		if err != nil {
			return "", "", fmt.Errorf("resolve music directory: %w", err)
		}
		if !fileutil.HasPrefix(imagePath, root) {
			return "", "", fmt.Errorf("artist thumb: %w", fileutil.ErrEscapesBase)
		}
	}
	info, err := os.Stat(imagePath)
	if err != nil {
		return "", "", fmt.Errorf("stat artwork: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("artwork is not a regular file")
	}
	return mbid, imagePath, nil
}

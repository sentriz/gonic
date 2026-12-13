package ctrlsubsonic

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"

	"go.senan.xyz/gonic/db"
	playlistp "go.senan.xyz/gonic/playlist"
	paramsp "go.senan.xyz/gonic/server/ctrlsubsonic/params"
	"go.senan.xyz/gonic/server/ctrlsubsonic/spec"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
	"go.senan.xyz/gonic/server/ctrlsubsonic/specidpaths"
)

func (c *Controller) ServeGetPlaylists(r *http.Request) *spec.Response {
	params := r.Context().Value(CtxParams).(paramsp.Params)
	user := r.Context().Value(CtxUser).(*db.User)
	paths, err := c.playlistStore.List()
	if err != nil {
		return spec.NewError(0, "error listing playlists: %v", err)
	}
	sub := spec.NewResponse()
	sub.Playlists = &spec.Playlists{
		List: []*spec.Playlist{},
	}
	for _, path := range paths {
		playlist, err := c.playlistStore.Read(path)
		if err != nil {
			return spec.NewError(0, "error reading playlist %q: %v", path, err)
		}
		if playlist.UserID != user.ID && !playlist.IsPublic {
			continue
		}
		playlistID := playlistIDEncode(path)
		rendered, err := playlistRender(c, params, playlist, playlistID, false)
		if err != nil {
			return spec.NewError(0, "error rendering playlist %q: %v", path, err)
		}
		sub.Playlists.List = append(sub.Playlists.List, rendered)
	}
	return sub
}

func (c *Controller) ServeGetPlaylist(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	params := r.Context().Value(CtxParams).(paramsp.Params)
	playlistID, err := params.GetFirstID("id", "playlistId")
	if err != nil {
		return spec.NewError(10, "please provide an `id` parameter")
	}
	playlist, err := c.playlistStore.Read(playlistIDDecode(playlistID))
	if err != nil {
		return spec.NewError(70, "playlist with id %s not found", playlistID)
	}
	if playlist.UserID != user.ID && !playlist.IsPublic {
		return spec.NewError(50, "you aren't allowed to read that user's playlist")
	}
	sub := spec.NewResponse()
	rendered, err := playlistRender(c, params, playlist, playlistID, true)
	if err != nil {
		return spec.NewError(0, "error rendering playlist: %v", err)
	}
	sub.Playlist = rendered
	return sub
}

func (c *Controller) ServeCreateOrUpdatePlaylist(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	params := r.Context().Value(CtxParams).(paramsp.Params)

	playlistID, _ := params.GetFirstID("id", "playlistId")
	playlistPath := playlistIDDecode(playlistID)

	var playlist playlistp.Playlist
	if playlistPath != "" {
		if pl, err := c.playlistStore.Read(playlistPath); err == nil && pl != nil {
			playlist = *pl
		}
	}

	if playlist.UserID != 0 && playlist.UserID != user.ID {
		return spec.NewError(50, "you aren't allowed update that user's playlist")
	}

	if val, err := params.Get("name"); err == nil {
		playlist.Name = val
	}

	// path not found, make sure we don't use caller's provided path since it might be in another user's dir
	if playlist.UserID == 0 {
		playlistPath = playlistp.NewPath(user.ID, playlist.Name)
		playlistID = playlistIDEncode(playlistPath)
	}

	playlist.UserID = user.ID
	playlist.UpdatedAt = time.Now()

	playlist.Items = nil
	ids, err := params.GetIDList("songId")
	if err != nil && !errors.Is(err, paramsp.ErrNoValues) {
		return spec.NewError(10, "please provide valid song ids: %v", err)
	}
	for _, id := range ids {
		r, err := specidpaths.Locate(c.dbc, id)
		if err != nil {
			return spec.NewError(70, "couldn't find a track with id %v: %v", id, err)
		}
		playlist.Items = append(playlist.Items, r.AbsPath())
	}

	if err := c.playlistStore.Write(playlistPath, &playlist); err != nil {
		return spec.NewError(0, "save playlist: %v", err)
	}

	sub := spec.NewResponse()
	rendered, err := playlistRender(c, params, &playlist, playlistID, true)
	if err != nil {
		return spec.NewError(0, "error rendering playlist: %v", err)
	}
	sub.Playlist = rendered
	return sub
}

func (c *Controller) ServeUpdatePlaylist(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	p := r.Context().Value(CtxParams).(paramsp.Params)

	playlistID, err := p.GetFirstID("id", "playlistId")
	if err != nil {
		return spec.NewError(10, "please provide an `id` or `playlistId` parameter")
	}
	playlistPath := playlistIDDecode(playlistID)
	playlist, err := c.playlistStore.Read(playlistPath)
	if err != nil {
		return spec.NewError(0, "find playlist: %v", err)
	}

	// update meta info
	if playlist.UserID != 0 && playlist.UserID != user.ID {
		return spec.NewResponse()
	}

	if val, err := p.Get("name"); err == nil {
		playlist.Name = val
	}
	if val, err := p.Get("comment"); err == nil {
		playlist.Comment = val
	}
	if val, err := p.GetBool("public"); err == nil {
		playlist.IsPublic = val
	}

	// delete items
	if indexes, err := p.GetIntList("songIndexToRemove"); err == nil {
		sort.Sort(sort.Reverse(sort.IntSlice(indexes)))
		for _, i := range indexes {
			playlist.Items = append(playlist.Items[:i], playlist.Items[i+1:]...)
		}
	}

	// add items
	ids, err := p.GetIDList("songIdToAdd")
	if err != nil && !errors.Is(err, paramsp.ErrNoValues) {
		return spec.NewError(10, "please provide valid song ids: %v", err)
	}
	for _, id := range ids {
		item, err := specidpaths.Locate(c.dbc, id)
		if err != nil {
			return spec.NewError(70, "couldn't find a track with id %v: %v", id, err)
		}
		playlist.Items = append(playlist.Items, item.AbsPath())
	}

	if err := c.playlistStore.Write(playlistPath, playlist); err != nil {
		return spec.NewError(0, "save playlist: %v", err)
	}
	return spec.NewResponse()
}

func (c *Controller) ServeDeletePlaylist(r *http.Request) *spec.Response {
	user := r.Context().Value(CtxUser).(*db.User)
	params := r.Context().Value(CtxParams).(paramsp.Params)
	playlistID, err := params.GetFirstID("id", "playlistId")
	if err != nil {
		return spec.NewError(10, "please provide an `id` or `playlistId` parameter")
	}
	playlistPath := playlistIDDecode(playlistID)
	playlist, err := c.playlistStore.Read(playlistPath)
	if err != nil {
		return spec.NewError(70, "playlist with id %s not found", playlistID)
	}
	if playlist.UserID != 0 && playlist.UserID != user.ID {
		return spec.NewError(50, "you aren't allowed to delete that user's playlist")
	}
	if err := c.playlistStore.Delete(playlistPath); err != nil {
		return spec.NewError(0, "delete playlist: %v", err)
	}
	return spec.NewResponse()
}

func playlistIDEncode(path string) specid.ID {
	return specid.ID{
		Type:        specid.Playlist,
		StringValue: base64.URLEncoding.EncodeToString([]byte(path)),
	}
}

func playlistIDDecode(id specid.ID) string {
	path, _ := base64.URLEncoding.DecodeString(id.StringValue)
	return string(path)
}

func playlistRender(c *Controller, params paramsp.Params, playlist *playlistp.Playlist, playlistID specid.ID, withItems bool) (*spec.Playlist, error) {
	user := &db.User{}
	if err := c.dbc.Where("id=?", playlist.UserID).Find(user).Error; err != nil {
		return nil, fmt.Errorf("find user by id: %w", err)
	}

	resp := &spec.Playlist{
		ID:      playlistID,
		Name:    playlist.Name,
		Comment: playlist.Comment,
		Created: playlist.UpdatedAt,
		Changed: playlist.UpdatedAt,
		Public:  playlist.IsPublic,
		Owner:   user.Name,
	}
	if playlist.CoverPath != "" {
		resp.CoverID = &playlistID
	}

	// songCount and duration count only the items found, with or without the items themselves, so
	// getPlaylists says what getPlaylist lists
	transcodeMeta := streamGetTranscodeMeta(c.dbc, user.ID, params.GetOr("c", ""))

	ids := make([]specid.ID, 0, len(playlist.Items))
	var trackIDs, podcastEpisodeIDs []int
	for _, path := range playlist.Items {
		id, err := specidpaths.Lookup(c.dbc, MusicPaths(c.musicPaths), c.podcastsPath, path)
		if err != nil {
			log.Printf("error looking up path %q: %s", path, err)
			continue
		}
		ids = append(ids, *id)
		switch id.Type {
		case specid.Track:
			trackIDs = append(trackIDs, id.Value)
		case specid.PodcastEpisode:
			podcastEpisodeIDs = append(podcastEpisodeIDs, id.Value)
		}
	}

	var children = map[specid.ID]*spec.TrackChild{}

	if len(trackIDs) > 0 {
		var tracks []*spec.TrackRow
		if err := c.dbc.Scopes(spec.LoadTrackByFolder(user.ID)).Where("tracks.id IN (?)", trackIDs).Find(&tracks).Error; err != nil {
			return nil, fmt.Errorf("load tracks by id: %w", err)
		}
		for _, track := range tracks {
			children[*track.SID()] = spec.NewTCTrackByFolder(track, track.Album)
		}
	}

	if len(podcastEpisodeIDs) > 0 {
		var podcastEpisodes []*db.PodcastEpisode
		if err := c.dbc.Preload("Podcast").Where("id IN (?)", podcastEpisodeIDs).Find(&podcastEpisodes).Error; err != nil {
			return nil, fmt.Errorf("load podcast episodes by id: %w", err)
		}
		for _, pe := range podcastEpisodes {
			children[*pe.SID()] = spec.NewTCPodcastEpisode(pe)
		}
	}

	for _, id := range ids {
		trch, ok := children[id]
		if !ok {
			continue
		}
		trch.TranscodeMeta = transcodeMeta
		resp.Duration += trch.Duration
		resp.SongCount++
		if withItems {
			resp.List = append(resp.List, trch)
		}
	}

	return resp, nil
}

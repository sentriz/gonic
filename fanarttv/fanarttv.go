package fanarttv

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"golang.org/x/time/rate"
)

const (
	base    = "https://webservice.fanart.tv"
	version = "v3.2"
	path    = "music"
)

type artistImage struct {
	Added         string `json:"added,omitempty"`
	Copyright     string `json:"copyright,omitempty"`
	Height        string `json:"height,omitempty"`
	ID            string `json:"id,omitempty"`
	Likes         string `json:"likes,omitempty"`
	URL           string `json:"url,omitempty"`
	Width         string `json:"width,omitempty"`
	CopyrightLink string `json:"copyright_link,omitempty"`
}

type response struct {
	Error                 string        `json:"error,omitempty"`
	Artistthumb           []artistImage `json:"artistthumb,omitempty"`
	ArtistthumbCount      int           `json:"artistthumb_count,omitempty"`
	Artistbackground      []artistImage `json:"artistbackground,omitempty"`
	ArtistbackgroundCount int           `json:"artistbackground_count,omitempty"`
}

func buildURL(artistID, token string) string {
	// https://webservice.fanart.tv/v3.2/music/%s?api_key=%s

	return fmt.Sprintf("%s/%s/%s/%s?api_key=%s", base, version, path, artistID, token)
}

type Client struct {
	hc        *http.Client
	limiter   *rate.Limiter
	tokenFunc func(context.Context) (string, error)
}

func NewClient(tokenFunc func(context.Context) (string, error)) *Client {
	return &Client{
		hc: http.DefaultClient,
		// conservative: fanarttv says nobody will
		// encounter rate limits... but you never know.
		limiter:   rate.NewLimiter(rate.Every(time.Second), 1),
		tokenFunc: tokenFunc,
	}
}

func (c *Client) FetchArtistImage(ctx context.Context, artistID string) (string, error) {
	if artistID == "" {
		return "", nil
	}

	if err := c.limiter.Wait(ctx); err != nil {
		return "", fmt.Errorf("rate limit: %w", err)
	}

	token, err := c.tokenFunc(ctx)
	if err != nil {
		return "", fmt.Errorf("fetch fanarttv token: %w", err)
	}

	url := buildURL(artistID, token)
	rawResp, err := c.hc.Get(url)
	if err != nil {
		return "", fmt.Errorf("get artist image: %w", err)
	}

	if rawResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http status %d", rawResp.StatusCode)
	}

	defer func() {
		_ = rawResp.Body.Close()
	}()

	var resp response
	if err := json.NewDecoder(rawResp.Body).Decode(&resp); err != nil {
		return "", fmt.Errorf("malformed artist image response: %w", err)
	}

	if resp.Error != "" {
		return "", fmt.Errorf("error %d: %s", rawResp.StatusCode, resp.Error)
	}

	if resp.ArtistthumbCount == 0 && resp.ArtistbackgroundCount == 0 {
		return "", nil
	}

	slices.SortFunc(resp.Artistthumb, func(a, b artistImage) int {
		return cmp.Compare(a.Likes, b.Likes)
	})

	slices.SortFunc(resp.Artistbackground, func(a, b artistImage) int {
		return cmp.Compare(a.Likes, b.Likes)
	})

	switch {
	case resp.ArtistbackgroundCount > 0:
		return resp.Artistbackground[0].URL, nil
	case resp.ArtistthumbCount > 0:
		return resp.Artistthumb[0].URL, nil
	default:
		return "", nil

	}
}

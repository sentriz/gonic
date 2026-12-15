package musicbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const BaseURL = "https://musicbrainz.org/ws/2/"

const (
	LinkTypeIDIsPerson     = "dd9886f2-1dfe-4270-97db-283f6839a666"
	LinkTypeIDMemberOfBand = "5be4c609-9afa-4ea0-910b-12ffb71e3821"
)

const (
	DirectionForward  = "forward"
	DirectionBackward = "backward"
)

var ErrNotFound = errors.New("not found")

type Client struct {
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
	Limiter    *rate.Limiter
}

func NewClient(userAgent string) *Client {

	return &Client{
		BaseURL: BaseURL,
		HTTPClient: &http.Client{
			Transport: &retryTransport{},
		},
		UserAgent: userAgent,
		Limiter:   rate.NewLimiter(rate.Every(time.Second), 1),
	}
}

func (c *Client) GetArtist(ctx context.Context, mbid string, inc ...string) (*Artist, error) {
	var a Artist
	if err := c.getInc(ctx, "artist", mbid, inc, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func (c *Client) GetArtistByName(ctx context.Context, name string) (*Artist, error) {
	type artistByNameRet struct {
		Artists []Artist `json:"artists"`
	}

	vals := url.Values{}
	var (
		as artistByNameRet
	)

	vals.Set("query", "artist:"+name)
	vals.Set("limit", "1")

	if err := c.get(ctx, "artist", "", vals, &as); err != nil {
		return nil, err
	}

	if len(as.Artists) == 0 {
		return &Artist{}, nil
	}

	return &(as.Artists[0]), nil
}

func (c *Client) GetRelease(ctx context.Context, mbid string, inc ...string) (*Release, error) {
	var r Release
	if err := c.getInc(ctx, "release", mbid, inc, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) getInc(ctx context.Context, entity, mbid string, inc []string, dest any) error {
	q := url.Values{}
	if len(inc) > 0 {
		q.Set("inc", strings.Join(inc, "+"))
	}

	return c.get(ctx, entity, mbid, q, dest)
}

func (c *Client) get(ctx context.Context, entity, mbid string, params url.Values, dest any) error {
	q := url.Values{}
	q.Set("fmt", "json")

	for k, v := range params {
		q[k] = append(q[k], v...)
	}

	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return fmt.Errorf("parse base url: %w", err)
	}
	u = u.JoinPath(entity, mbid)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("User-Agent", c.UserAgent)

	return c.do(req, dest)
}

func (c *Client) do(req *http.Request, dest any) error {
	if err := c.Limiter.Wait(req.Context()); err != nil {
		return fmt.Errorf("rate limit: %w", err)
	}

	resp, err := c.HTTPClient.Do(req) //nolint:gosec // base url is admin-configured
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return StatusError(resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(dest); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

type Artist struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Type           string     `json:"type"`
	SortName       string     `json:"sort-name"`
	Disambiguation string     `json:"disambiguation"`
	Area           *Area      `json:"area"`
	BeginArea      *Area      `json:"begin-area"`
	LifeSpan       LifeSpan   `json:"life-span"`
	Relations      []Relation `json:"relations"`
}

type Release struct {
	ID             string        `json:"id"`
	Title          string        `json:"title"`
	Disambiguation string        `json:"disambiguation"`
	ReleaseGroup   *ReleaseGroup `json:"release-group"`
}

type ReleaseGroup struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Disambiguation string `json:"disambiguation"`
}

type Area struct {
	Name string `json:"name"`
}

type LifeSpan struct {
	Begin string `json:"begin"`
	End   string `json:"end"`
	Ended bool   `json:"ended"`
}

type Relation struct {
	Type       string `json:"type"`
	TypeID     string `json:"type-id"`
	Direction  string `json:"direction"`
	TargetType string `json:"target-type"`
	Artist     Artist `json:"artist"`
}

type StatusError int

func (e StatusError) Error() string {
	return fmt.Sprintf("status %d", e)
}

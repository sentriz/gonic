package musicbrainz

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	attempts = 30                     // total tries, including the first
	base     = 800 * time.Millisecond // fallback backoff when no Retry-After
	maxWait  = 30 * time.Second       // cap on any single wait
)

type retryTransport struct{ Base http.RoundTripper }

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := t.Base
	if rt == nil {
		rt = http.DefaultTransport
	}
	ctx := req.Context()
	// Only replay if the body can be rewound (GetBody is set for
	// bytes.Buffer/bytes.Reader/strings.Reader bodies), and only for methods
	// where a repeat can't duplicate a write.
	retryable := (req.Body == nil || req.GetBody != nil) && idempotent(req.Method)

	for i := 1; ; i++ {
		r := req
		if i > 1 {
			r = req.Clone(ctx)
			if req.GetBody != nil {
				b, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				r.Body = b
			}
		}

		resp, err := rt.RoundTrip(r)
		if err == nil && (!retryable || i == attempts || (resp.StatusCode != 429 && resp.StatusCode != 503)) {
			return resp, nil
		}
		if err != nil && (!retryable || i == attempts || ctx.Err() != nil) {
			return nil, err
		}

		wait := backoff(i)
		if resp != nil {
			if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok && d > 0 {
				wait = min(d, maxWait)
			}
			// Drain (bounded) then close so the connection stays reusable.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
		}
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// parseRetryAfter reads a Retry-After value: delay-seconds or an HTTP-date.
// A past date or a non-positive delay yields (0, true), meaning "retry now".
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		if s <= 0 {
			return 0, true
		}
		return time.Duration(min(s, 86400)) * time.Second, true
	}
	if ts, err := http.ParseTime(v); err == nil {
		return max(0, ts.Sub(now)), true
	}
	return 0, false
}

func idempotent(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace,
		http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// backoff is exponential with equal jitter: half fixed, half random.
func backoff(i int) time.Duration {
	d := min(base<<(i-1), maxWait)
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

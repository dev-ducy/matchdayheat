// Package espn reads ESPN's public site API. The API is undocumented and
// unsupported, so everything here is defensive: rate-limited, retried, size
// capped, and tolerant of missing fields.
package espn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

const (
	defaultBase = "https://site.api.espn.com/apis/site/v2/sports/soccer"
	crestHost   = "a.espncdn.com"
	userAgent   = "matchdayheat/0.1"
	maxJSON     = 16 << 20
	maxCrest    = 1 << 20
	crestSize   = 160
)

// Observer is told about every upstream request, for metrics.
type Observer func(kind string, err error)

type Client struct {
	base     string
	http     *http.Client
	interval time.Duration
	observe  Observer

	mu   sync.Mutex
	next time.Time
}

type Option func(*Client)

func WithBaseURL(u string) Option          { return func(c *Client) { c.base = strings.TrimRight(u, "/") } }
func WithObserver(o Observer) Option       { return func(c *Client) { c.observe = o } }
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// New returns a client that leaves at least minInterval between requests.
func New(minInterval time.Duration, opts ...Option) *Client {
	c := &Client{
		base:     defaultBase,
		http:     &http.Client{Timeout: 30 * time.Second},
		interval: minInterval,
		observe:  func(string, error) {},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Client) Name() string { return "espn" }

func (c *Client) Fixtures(ctx context.Context, leagueID string, day model.Day) (*model.FixtureDay, error) {
	u := fmt.Sprintf("%s/%s/scoreboard?dates=%s&limit=200", c.base, url.PathEscape(leagueID), day.Compact())
	body, _, err := c.get(ctx, "scoreboard", u, maxJSON)
	if err != nil {
		return nil, err
	}
	return parseScoreboard(body, leagueID)
}

func (c *Client) Detail(ctx context.Context, leagueID, matchID string) (*model.Detail, []byte, error) {
	u := fmt.Sprintf("%s/%s/summary?event=%s", c.base, url.PathEscape(leagueID), url.QueryEscape(matchID))
	body, _, err := c.get(ctx, "summary", u, maxJSON)
	if err != nil {
		return nil, nil, err
	}
	d, err := parseSummary(body, leagueID)
	if err != nil {
		return nil, nil, err
	}
	trimmed, err := trimSummary(body)
	if err != nil {
		return nil, nil, err
	}
	return d, trimmed, nil
}

// Crest fetches a crest at a small size. Only ESPN's image host is allowed:
// the URL comes from upstream data, and we must not be steerable into
// fetching arbitrary addresses.
//
// The site is dark, and a few crests (a navy cockerel, say) all but vanish on
// it. ESPN publishes a variant for dark backgrounds, but that variant also
// turns many coloured crests plain white, so it is used only when the normal
// crest is too dark to see.
func (c *Client) Crest(ctx context.Context, raw string) ([]byte, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != crestHost {
		return nil, "", fmt.Errorf("espn: refusing crest url %q", raw)
	}
	resized := func(path string) string {
		return fmt.Sprintf("https://%s/combiner/i?img=%s&w=%d&h=%d", crestHost, url.QueryEscape(path), crestSize, crestSize)
	}
	data, ctype, err := c.image(ctx, resized(u.Path))
	if err != nil {
		if data, ctype, err = c.image(ctx, u.String()); err != nil {
			return nil, "", fmt.Errorf("espn: no usable crest at %q", raw)
		}
	}
	if darkPath := strings.Replace(u.Path, "/500/", "/500-dark/", 1); darkPath != u.Path && tooDark(data) {
		if d, t, err := c.image(ctx, resized(darkPath)); err == nil && !tooDark(d) {
			return d, t, nil
		}
	}
	return data, ctype, nil
}

func (c *Client) image(ctx context.Context, target string) ([]byte, string, error) {
	data, ctype, err := c.get(ctx, "crest", target, maxCrest)
	if err != nil {
		return nil, "", err
	}
	ctype = strings.TrimSpace(strings.Split(ctype, ";")[0])
	switch ctype {
	case "image/png", "image/jpeg", "image/webp":
		return data, ctype, nil
	}
	return nil, "", fmt.Errorf("espn: unexpected content type %q", ctype)
}

// darkLimit is the average brightness (0 black, 1 white) below which a crest
// is hard to make out on the site's near-black background.
const darkLimit = 0.06

// tooDark reports whether a crest is darker than darkLimit. Anything that is
// not a readable PNG counts as fine.
func tooDark(data []byte) bool {
	b, ok := brightness(data)
	return ok && b < darkLimit
}

// brightness is the average luminance of a PNG's visible pixels.
func brightness(data []byte) (float64, bool) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, false
	}
	lin := func(v uint32) float64 { // sRGB channel (16-bit) to linear light
		f := float64(v) / 65535
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	var sum, weight float64
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA() // premultiplied
			if a < 0x2000 {
				continue
			}
			alpha := float64(a) / 65535
			un := func(v uint32) uint32 { return uint32(math.Min(65535, float64(v)/alpha)) }
			sum += alpha * (0.2126*lin(un(r)) + 0.7152*lin(un(g)) + 0.0722*lin(un(bl)))
			weight += alpha
		}
	}
	if weight == 0 {
		return 0, false
	}
	return sum / weight, true
}

type statusError struct{ code int }

func (e statusError) Error() string { return fmt.Sprintf("espn: http %d", e.code) }

func retryable(err error) bool {
	var se statusError
	if errors.As(err, &se) {
		return se.code == http.StatusTooManyRequests || se.code >= 500
	}
	return true // network errors and client timeouts
}

func (c *Client) get(ctx context.Context, kind, u string, limit int64) ([]byte, string, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<attempt) * time.Second
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(backoff):
			}
		}
		if err := c.wait(ctx); err != nil {
			return nil, "", err
		}
		body, ctype, err := c.once(ctx, u, limit)
		c.observe(kind, err)
		if err == nil {
			return body, ctype, nil
		}
		lastErr = err
		if ctx.Err() != nil || !retryable(err) {
			break
		}
	}
	return nil, "", lastErr
}

// wait blocks until this caller's slot in the request schedule comes up.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	slot := c.next
	if slot.Before(now) {
		slot = now
	}
	c.next = slot.Add(c.interval)
	c.mu.Unlock()

	if d := time.Until(slot); d > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	return nil
}

func (c *Client) once(ctx context.Context, u string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, "", statusError{resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > limit {
		return nil, "", fmt.Errorf("espn: response over %d bytes", limit)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

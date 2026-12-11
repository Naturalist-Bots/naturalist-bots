// Package ebird implements eBird sources: notable observations and checklists.
package ebird

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// DefaultBaseURL is the eBird API.
const DefaultBaseURL = "https://api.ebird.org"

// eBird allows 25 requests per 5 seconds and 500 per hour (its Ratelimit-Policy
// header). One request every 250 ms stays under the first.
const (
	defaultMinInterval = 250 * time.Millisecond
	defaultRetryWait   = 5 * time.Second
	maxRetryWait       = 10 * time.Second
	maxAttempts        = 3
)

// Client calls the eBird API. All eBird sources share one, so they share its pacing.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	// MinInterval is the minimum time between requests.
	MinInterval time.Duration
	// RetryWait is how long to wait after a 429 that has no Retry-After header.
	RetryWait time.Duration

	mu   sync.Mutex
	last time.Time
}

// NewClient returns a client with sensible timeouts.
func NewClient(baseURL, apiKey string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey,
		HTTP: &http.Client{Timeout: 30 * time.Second}, MinInterval: defaultMinInterval, RetryWait: defaultRetryWait}
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	Status int
	URL    string
	Body   string
	// RetryAfter is the response's Retry-After, or zero.
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("eBird %s: HTTP %d: %s", e.URL, e.Status, e.Body)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) throttle(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := sleep(ctx, c.MinInterval-time.Since(c.last)); err != nil {
		return err
	}
	c.last = time.Now()
	return nil
}

// get fetches path, retrying briefly when rate limited. A long Retry-After means the
// hourly allowance is gone, so that fails at once and the next poll tries again.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	for attempt := 1; ; attempt++ {
		if err := c.throttle(ctx); err != nil {
			return err
		}
		err := c.getOnce(ctx, path, q, out)
		var he *HTTPError
		if attempt == maxAttempts || !errors.As(err, &he) || he.Status != http.StatusTooManyRequests {
			return err
		}
		wait := he.RetryAfter
		if wait == 0 {
			wait = c.RetryWait
		}
		if wait > maxRetryWait {
			return err
		}
		if sleep(ctx, wait) != nil {
			return err
		}
	}
}

func (c *Client) getOnce(ctx context.Context, path string, q url.Values, out any) error {
	u := c.BaseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-eBirdApiToken", c.APIKey)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		he := &HTTPError{Status: resp.StatusCode, URL: path, Body: strings.TrimSpace(string(body))}
		if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
			he.RetryAfter = time.Duration(secs) * time.Second
		}
		return he
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("eBird %s: decode: %w", path, err)
	}
	return nil
}

// regionPattern accepts country (US), subnational1 (US-IL), subnational2 (US-IL-031)
// and location (L123456) codes. Anything else never reaches a URL. Subnational2 codes
// outside the US aren't always three digits (CA-ON-TO, GB-ENG-LND), so the last part
// allows up to three letters or digits; RegionInfo confirms the code exists.
var (
	regionPattern = regexp.MustCompile(`^[A-Z]{2}(-[A-Z0-9]{1,3}(-[A-Z0-9]{1,3})?)?$|^L\d+$`)
	locPattern    = regexp.MustCompile(`^L\d+$`)
)

// RegionLevel classifies a validated code.
type RegionLevel int

const (
	LevelCountry RegionLevel = iota
	LevelSubnational1
	LevelSubnational2
	LevelLocation
)

// ParseRegion upper-cases and checks a region or location code.
func ParseRegion(code string) (string, RegionLevel, error) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if !regionPattern.MatchString(c) {
		return "", 0, source.InvalidQuery(fmt.Sprintf("%q isn't an eBird region or location code (examples: US-IL, US-IL-031, L123456)", code))
	}
	if locPattern.MatchString(c) {
		return c, LevelLocation, nil
	}
	switch strings.Count(c, "-") {
	case 0:
		return c, LevelCountry, nil
	case 1:
		return c, LevelSubnational1, nil
	default:
		return c, LevelSubnational2, nil
	}
}

// RegionInfo returns eBird's display name for a region or location, confirming it exists.
func (c *Client) RegionInfo(ctx context.Context, code string) (string, error) {
	var info struct {
		Result string `json:"result"`
	}
	err := c.get(ctx, "/v2/ref/region/info/"+url.PathEscape(code), nil, &info)
	var he *HTTPError
	if errors.As(err, &he) && (he.Status == http.StatusBadRequest || he.Status == http.StatusNotFound) {
		return "", source.InvalidQuery(fmt.Sprintf("eBird doesn't recognise %s", code))
	}
	if err != nil {
		return "", err
	}
	if info.Result == "" {
		return "", source.InvalidQuery(fmt.Sprintf("eBird doesn't recognise %s", code))
	}
	return info.Result, nil
}

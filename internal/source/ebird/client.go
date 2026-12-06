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
	"strings"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// DefaultBaseURL is the eBird API.
const DefaultBaseURL = "https://api.ebird.org"

// Client calls the eBird API.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// NewClient returns a client with sensible timeouts.
func NewClient(baseURL, apiKey string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	Status int
	URL    string
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("eBird %s: HTTP %d: %s", e.URL, e.Status, e.Body)
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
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
		return &HTTPError{Status: resp.StatusCode, URL: path, Body: strings.TrimSpace(string(body))}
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

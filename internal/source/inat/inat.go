// Package inat implements the iNaturalist observations source.
package inat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// Defaults.
const (
	DefaultBaseURL         = "https://api.inaturalist.org"
	DefaultVolumeThreshold = 500
	DefaultMaxPages        = 5
	perPage                = 200
	// Color is iNaturalist's green.
	Color = 0x74ac00
	// adminLevelState: places at state level or above (country 0, state 10) need a taxon.
	adminLevelState = 10
)

// Client calls the iNaturalist API at no more than one request per second.
type Client struct {
	BaseURL   string
	UserAgent string
	HTTP      *http.Client
	// MinInterval between requests (iNat asks for ≤ 1 request/second).
	MinInterval time.Duration

	mu   sync.Mutex
	last time.Time
}

// NewClient returns a client.
func NewClient(baseURL, userAgent string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), UserAgent: userAgent,
		HTTP: &http.Client{Timeout: 30 * time.Second}, MinInterval: time.Second}
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	Status int
	Path   string
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("iNat %s: HTTP %d: %s", e.Path, e.Status, e.Body)
}

func (c *Client) throttle(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := c.MinInterval - time.Since(c.last); wait > 0 {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	c.last = time.Now()
	return nil
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if err := c.throttle(ctx); err != nil {
		return err
	}
	u := c.BaseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &HTTPError{Status: resp.StatusCode, Path: path, Body: strings.TrimSpace(string(body))}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("iNat %s: decode: %w", path, err)
	}
	return nil
}

// rawObservation is the subset of /v1/observations results we use.
type rawObservation struct {
	ID             int64  `json:"id"`
	URI            string `json:"uri"`
	QualityGrade   string `json:"quality_grade"`
	ObservedOn     string `json:"observed_on"`
	TimeObservedAt string `json:"time_observed_at"`
	PlaceGuess     string `json:"place_guess"`
	Location       string `json:"location"`
	Taxon          *struct {
		ID                  int64  `json:"id"`
		Name                string `json:"name"`
		PreferredCommonName string `json:"preferred_common_name"`
	} `json:"taxon"`
	User *struct {
		Login string `json:"login"`
		Name  string `json:"name"`
	} `json:"user"`
	Photos []struct {
		URL         string `json:"url"`
		Attribution string `json:"attribution"`
	} `json:"photos"`
}

type obsResponse struct {
	TotalResults int              `json:"total_results"`
	Results      []rawObservation `json:"results"`
}

func (r rawObservation) toModel() model.Observation {
	o := model.Observation{
		Source:          model.SourceINat,
		ID:              strconv.FormatInt(r.ID, 10),
		URL:             r.URI,
		QualityGrade:    r.QualityGrade,
		ObservedDisplay: r.ObservedOn,
		Location:        model.Location{Name: r.PlaceGuess},
		DedupKey:        strconv.FormatInt(r.ID, 10),
	}
	if o.URL == "" {
		o.URL = fmt.Sprintf("https://www.inaturalist.org/observations/%d", r.ID)
	}
	if t, err := time.Parse(time.RFC3339, r.TimeObservedAt); err == nil {
		o.ObservedAt = t
	} else if t, err := time.Parse("2006-01-02", r.ObservedOn); err == nil {
		o.ObservedAt = t
	}
	if r.Taxon != nil {
		o.TaxonID = r.Taxon.ID
		o.ScientificName = r.Taxon.Name
		o.CommonName = r.Taxon.PreferredCommonName
	}
	if r.User != nil {
		o.Observer = r.User.Login
		if r.User.Name != "" {
			o.Observer = r.User.Name + " (" + r.User.Login + ")"
		}
	}
	if lat, lng, ok := strings.Cut(r.Location, ","); ok {
		o.Location.Lat, _ = strconv.ParseFloat(lat, 64)
		o.Location.Lng, _ = strconv.ParseFloat(lng, 64)
	}
	for _, p := range r.Photos {
		// The API returns square thumbnails; "medium" is a better size for embeds.
		o.PhotoURLs = append(o.PhotoURLs, strings.Replace(p.URL, "/square.", "/medium.", 1))
	}
	if len(r.Photos) > 0 {
		o.PhotoAttribution = r.Photos[0].Attribution
	}
	return o
}

// Source is the iNaturalist observations source.
type Source struct {
	Client          *Client
	VolumeThreshold int
	MaxPages        int
	Log             *slog.Logger
	Now             func() time.Time
}

// New returns the source.
func New(c *Client, volumeThreshold, maxPages int, log *slog.Logger) *Source {
	if volumeThreshold <= 0 {
		volumeThreshold = DefaultVolumeThreshold
	}
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}
	if log == nil {
		log = slog.Default()
	}
	return &Source{Client: c, VolumeThreshold: volumeThreshold, MaxPages: maxPages, Log: log, Now: time.Now}
}

// Type implements source.Source.
func (s *Source) Type() string { return model.SourceINat }

func baseParams(q model.Query) url.Values {
	v := url.Values{"verifiable": {"true"}}
	if q.PlaceID != 0 {
		v.Set("place_id", strconv.FormatInt(q.PlaceID, 10))
	}
	if q.ProjectID != "" {
		v.Set("project_id", q.ProjectID)
	}
	if q.TaxonID != 0 {
		v.Set("taxon_id", strconv.FormatInt(q.TaxonID, 10))
	}
	return v
}

// maxID returns the highest observation ID matching q (0 if none).
func (s *Source) maxID(ctx context.Context, q model.Query) (int64, error) {
	v := baseParams(q)
	v.Set("order_by", "id")
	v.Set("order", "desc")
	v.Set("per_page", "1")
	var r obsResponse
	if err := s.Client.get(ctx, "/v1/observations", v, &r); err != nil {
		return 0, err
	}
	if len(r.Results) == 0 {
		return 0, nil
	}
	return r.Results[0].ID, nil
}

// InitCursor implements source.Cursored: polling starts from the current maximum ID.
func (s *Source) InitCursor(ctx context.Context, q model.Query) (int64, error) {
	return s.maxID(ctx, q)
}

// PreviewCursor implements source.Previewer: a cursor just below the first observation
// created in the last 24 hours, so a dry run shows roughly a day of results.
func (s *Source) PreviewCursor(ctx context.Context, q model.Query) (int64, error) {
	v := baseParams(q)
	v.Set("order_by", "id")
	v.Set("order", "asc")
	v.Set("per_page", "1")
	v.Set("created_d1", s.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339))
	var r obsResponse
	if err := s.Client.get(ctx, "/v1/observations", v, &r); err != nil {
		return 0, err
	}
	if len(r.Results) == 0 {
		return s.maxID(ctx, q)
	}
	return r.Results[0].ID - 1, nil
}

// Fetch returns verifiable observations with IDs above cursor, oldest first, reading at most
// MaxPages pages. Anything beyond the budget is skipped (counted in Omitted) and the
// cursor jumps past it.
func (s *Source) Fetch(ctx context.Context, q model.Query, cursor int64) (source.Result, error) {
	if q.PlaceID == 0 && q.ProjectID == "" {
		return source.Result{}, errors.New("iNat query needs a place or project")
	}
	var res source.Result
	above := cursor
	for page := 0; page < s.MaxPages; page++ {
		v := baseParams(q)
		v.Set("order_by", "id")
		v.Set("order", "asc")
		v.Set("id_above", strconv.FormatInt(above, 10))
		v.Set("per_page", strconv.Itoa(perPage))
		var r obsResponse
		if err := s.Client.get(ctx, "/v1/observations", v, &r); err != nil {
			return source.Result{}, err
		}
		for _, raw := range r.Results {
			res.Observations = append(res.Observations, raw.toModel())
			if raw.ID > res.MaxCursor {
				res.MaxCursor = raw.ID
			}
			above = raw.ID
		}
		remaining := r.TotalResults - len(r.Results)
		if len(r.Results) < perPage || remaining <= 0 {
			return res, nil
		}
		if page == s.MaxPages-1 {
			res.Omitted = remaining
			max, err := s.maxID(ctx, q)
			if err != nil {
				return source.Result{}, err
			}
			if max > res.MaxCursor {
				res.MaxCursor = max
			}
			s.Log.Warn("iNat page budget reached; skipping the rest", "query", q.String(), "skipped", remaining)
		}
	}
	return res, nil
}

var projectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9\-_]{0,99}$`)

// Validate checks that the place, project and taxon exist and that the query isn't too busy:
// state-level or larger places need a taxon, and every query must average no more than
// VolumeThreshold new observations a day.
func (s *Source) Validate(ctx context.Context, q model.Query) (model.Query, error) {
	q.Region = ""
	q.ProjectID = strings.ToLower(strings.TrimSpace(q.ProjectID))
	if q.PlaceID == 0 && q.ProjectID == "" {
		return q, source.InvalidQuery("Give an iNaturalist place, a project, or both.")
	}
	if q.ProjectID != "" && !projectPattern.MatchString(q.ProjectID) {
		return q, source.InvalidQuery(fmt.Sprintf("%q isn't an iNaturalist project slug or ID.", q.ProjectID))
	}
	if q.PlaceID != 0 {
		var r struct {
			Results []struct {
				ID         int64  `json:"id"`
				Name       string `json:"display_name"`
				AdminLevel *int   `json:"admin_level"`
			} `json:"results"`
		}
		if err := s.Client.get(ctx, fmt.Sprintf("/v1/places/%d", q.PlaceID), nil, &r); err != nil {
			return q, notFoundOr(err, fmt.Sprintf("iNaturalist has no place %d.", q.PlaceID))
		}
		if len(r.Results) == 0 {
			return q, source.InvalidQuery(fmt.Sprintf("iNaturalist has no place %d.", q.PlaceID))
		}
		if lvl := r.Results[0].AdminLevel; lvl != nil && *lvl <= adminLevelState && q.TaxonID == 0 {
			return q, source.InvalidQuery(fmt.Sprintf("%s is a state or larger: add a taxon (e.g. birds, 3) to keep the feed manageable.", r.Results[0].Name))
		}
	}
	if q.ProjectID != "" {
		var r struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
		}
		if err := s.Client.get(ctx, "/v1/projects/"+url.PathEscape(q.ProjectID), nil, &r); err != nil {
			return q, notFoundOr(err, fmt.Sprintf("iNaturalist has no project %q.", q.ProjectID))
		}
		if len(r.Results) == 0 {
			return q, source.InvalidQuery(fmt.Sprintf("iNaturalist has no project %q.", q.ProjectID))
		}
	}
	if q.TaxonID != 0 {
		var r struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
		}
		if err := s.Client.get(ctx, fmt.Sprintf("/v1/taxa/%d", q.TaxonID), nil, &r); err != nil {
			return q, notFoundOr(err, fmt.Sprintf("iNaturalist has no taxon %d.", q.TaxonID))
		}
		if len(r.Results) == 0 {
			return q, source.InvalidQuery(fmt.Sprintf("iNaturalist has no taxon %d.", q.TaxonID))
		}
	}
	v := baseParams(q)
	v.Set("per_page", "0")
	v.Set("created_d1", s.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339))
	var r obsResponse
	if err := s.Client.get(ctx, "/v1/observations", v, &r); err != nil {
		return q, err
	}
	if r.TotalResults > s.VolumeThreshold {
		return q, source.InvalidQuery(fmt.Sprintf("That would be about %d posts a day (the limit is %d). Narrow it with a smaller place or a taxon.", r.TotalResults, s.VolumeThreshold))
	}
	return q, nil
}

func notFoundOr(err error, msg string) error {
	var he *HTTPError
	if errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Status == http.StatusUnprocessableEntity || he.Status == http.StatusBadRequest) {
		return source.InvalidQuery(msg)
	}
	return err
}

// ValidateOffline checks an import file's iNat query without network access.
func ValidateOffline(q model.Query) error {
	if q.PlaceID == 0 && q.ProjectID == "" {
		return source.InvalidQuery("iNat subscriptions need a placeId or projectId")
	}
	if q.ProjectID != "" && !projectPattern.MatchString(q.ProjectID) {
		return source.InvalidQuery(fmt.Sprintf("bad projectId %q", q.ProjectID))
	}
	return nil
}

var qualityNames = map[string]string{
	"research": "Research Grade",
	"needs_id": "Needs ID",
	"casual":   "Casual",
}

// Format renders "Common name (Scientific name) | Place" with observer, date, grade and photo.
func (s *Source) Format(o model.Observation) sink.Message {
	name := o.ScientificName
	if o.CommonName != "" && o.ScientificName != "" {
		name = fmt.Sprintf("%s (%s)", o.CommonName, o.ScientificName)
	} else if o.CommonName != "" {
		name = o.CommonName
	}
	if name == "" {
		name = "Unknown taxon"
	}
	title := name
	if o.Location.Name != "" {
		title += " | " + o.Location.Name
	}
	grade := qualityNames[o.QualityGrade]
	if grade == "" {
		grade = o.QualityGrade
	}
	m := sink.Message{
		Title: title,
		URL:   o.URL,
		Color: Color,
		Fields: []sink.Field{
			{Name: "Observer", Value: o.Observer, Inline: true},
			{Name: "Observed", Value: o.ObservedDisplay, Inline: true},
			{Name: "Quality grade", Value: grade, Inline: true},
		},
		Footer: "Data: iNaturalist.org",
	}
	if len(o.PhotoURLs) > 0 {
		m.ImageURL = o.PhotoURLs[0]
		// Photos stay under their owners' licenses: keep the credit and license with them.
		if o.PhotoAttribution != "" {
			m.Footer += " · Photo " + o.PhotoAttribution
		}
	}
	return m
}

// Summary lists the taxa over the per-poll cap.
func (s *Source) Summary(names []string, more int) sink.Message {
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	desc := strings.Join(uniq, ", ")
	if hidden := more - len(names); hidden > 0 {
		if desc != "" {
			desc += ", "
		}
		desc += fmt.Sprintf("plus %d not fetched this time", hidden)
	}
	return sink.Message{Title: fmt.Sprintf("…and %d more observations", more), Description: desc, Color: Color}
}

var (
	_ source.Source    = (*Source)(nil)
	_ source.Cursored  = (*Source)(nil)
	_ source.Validator = (*Source)(nil)
)

package ebird

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

// ChecklistColor distinguishes checklist posts from notable sightings.
const ChecklistColor = 0x2b6cb0

// ChecklistWindow is how far back feed entries are considered. It must stay well inside
// the 7-day seen TTL so an expired seen key can never resurface an old checklist.
const ChecklistWindow = 2 * 24 * time.Hour

const checklistCacheTTL = 3 * 24 * time.Hour

// feedEntry is one item from /v2/product/lists.
type feedEntry struct {
	SubID           string `json:"subId"`
	UserDisplayName string `json:"userDisplayName"`
	NumSpecies      int    `json:"numSpecies"`
	ObsDt           string `json:"obsDt"`
	ObsTime         string `json:"obsTime"`
	IsoObsDate      string `json:"isoObsDate"`
	Loc             struct {
		LocID            string  `json:"locId"`
		Name             string  `json:"name"`
		Lat              float64 `json:"latitude"`
		Lng              float64 `json:"longitude"`
		CountryCode      string  `json:"countryCode"`
		Subnational1Code string  `json:"subnational1Code"`
		Subnational1Name string  `json:"subnational1Name"`
		Subnational2Code string  `json:"subnational2Code"`
		Subnational2Name string  `json:"subnational2Name"`
	} `json:"loc"`
}

// observedAt parses the entry's date, preferring isoObsDate ("2026-01-14 08:30").
func (f feedEntry) observedAt() (time.Time, string, bool) {
	if f.IsoObsDate != "" {
		if t, _, err := ParseObsDate(f.IsoObsDate); err == nil {
			return t, f.IsoObsDate, true
		}
	}
	// Older format: obsDt "14 Jan 2026", obsTime "08:30".
	if t, err := time.Parse("2 Jan 2006 15:04", strings.TrimSpace(f.ObsDt+" "+f.ObsTime)); err == nil {
		return t, t.Format("2006-01-02 15:04"), true
	}
	if t, err := time.Parse("2 Jan 2006", f.ObsDt); err == nil {
		return t, t.Format("2006-01-02"), true
	}
	return time.Time{}, "", false
}

// checklistView is /v2/product/checklist/view/{subId}.
type checklistView struct {
	SubID           string   `json:"subId"`
	DurationHrs     *float64 `json:"durationHrs"`
	AllObsReported  bool     `json:"allObsReported"`
	ObsDt           string   `json:"obsDt"`
	UserDisplayName string   `json:"userDisplayName"`
	NumSpecies      int      `json:"numSpecies"`
	Obs             []struct {
		SpeciesCode string `json:"speciesCode"`
		HowManyStr  string `json:"howManyStr"`
	} `json:"obs"`
}

// Checklists is the per-checklist feed for a county or hotspot.
type Checklists struct {
	Client   *Client
	Store    store.Store
	Taxonomy *Taxonomy
	Now      func() time.Time
}

// NewChecklists returns the source. The store caches checklist details and the taxonomy.
func NewChecklists(c *Client, st store.Store) *Checklists {
	return &Checklists{Client: c, Store: st, Taxonomy: NewTaxonomy(c, st), Now: time.Now}
}

// Type implements source.Source.
func (c *Checklists) Type() string { return model.SourceEBirdChecklists }

// Bulk implements source.Bulk: each checklist posted is its own request.
func (c *Checklists) Bulk() bool { return true }

// Validate allows counties (subnational2) and hotspots only.
func (c *Checklists) Validate(ctx context.Context, q model.Query) (model.Query, error) {
	region, level, err := ParseRegion(q.Region)
	if err != nil {
		return q, err
	}
	if level != LevelSubnational2 && level != LevelLocation {
		return q, source.InvalidQuery("Checklist feeds work for a county (like US-IL-031) or a hotspot (like L123456), not a whole state or country: those get too many checklists.")
	}
	if _, err := c.Client.RegionInfo(ctx, region); err != nil {
		return q, err
	}
	return model.Query{Region: region}, nil
}

// ValidateChecklistsOffline checks syntax and level only (for import files).
func ValidateChecklistsOffline(q model.Query) error {
	_, level, err := ParseRegion(q.Region)
	if err != nil {
		return err
	}
	if level != LevelSubnational2 && level != LevelLocation {
		return source.InvalidQuery("checklist feeds need a county or hotspot")
	}
	return nil
}

func checklistCacheKey(subID string) string { return store.PrefixCache + "checklist/" + subID }

// Fetch returns checklists from the last two days, oldest first. It's one request: Detail
// adds each checklist's species, duration and completeness.
func (c *Checklists) Fetch(ctx context.Context, q model.Query, _ int64) (source.Result, error) {
	region, level, err := ParseRegion(q.Region)
	if err != nil {
		return source.Result{}, err
	}
	if level != LevelSubnational2 && level != LevelLocation {
		return source.Result{}, fmt.Errorf("checklists: %s is not a county or hotspot", region)
	}
	var feed []feedEntry
	if err := c.Client.get(ctx, "/v2/product/lists/"+region, url.Values{"maxResults": {"200"}}, &feed); err != nil {
		return source.Result{}, err
	}
	// The feed has no date window (a quiet hotspot's latest 200 can span months),
	// so only recent entries are considered.
	cutoff := c.Now().Add(-ChecklistWindow).Format("2006-01-02")
	var obs []model.Observation
	seen := map[string]bool{}
	for _, f := range feed {
		if f.SubID == "" || seen[f.SubID] {
			continue
		}
		seen[f.SubID] = true
		t, display, ok := f.observedAt()
		if !ok || display[:10] < cutoff {
			continue
		}
		obs = append(obs, toChecklistObservation(f, t, display))
	}
	sort.SliceStable(obs, func(i, j int) bool { return obs[i].ObservedDisplay < obs[j].ObservedDisplay })
	return source.Result{Observations: obs}, nil
}

// Detail implements source.Detailer.
func (c *Checklists) Detail(ctx context.Context, o model.Observation) (model.Observation, error) {
	tax, err := c.Taxonomy.Get(ctx)
	if err != nil {
		return o, fmt.Errorf("taxonomy: %w", err)
	}
	v, err := c.view(ctx, o.ChecklistID)
	if err != nil {
		return o, err
	}
	if o.Observer == "" {
		o.Observer = v.UserDisplayName
	}
	o.Checklist = toChecklist(v, tax)
	return o, nil
}

func (c *Checklists) view(ctx context.Context, subID string) (checklistView, error) {
	key := checklistCacheKey(subID)
	if v, err := store.GetJSON[checklistView](ctx, c.Store, key); err == nil {
		return v, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return v, err
	}
	var v checklistView
	if err := c.Client.get(ctx, "/v2/product/checklist/view/"+url.PathEscape(subID), nil, &v); err != nil {
		return v, err
	}
	if err := store.PutJSON(ctx, c.Store, key, v, checklistCacheTTL); err != nil {
		return v, err
	}
	return v, nil
}

func toChecklist(v checklistView, tax map[string]Taxon) *model.Checklist {
	type line struct {
		e     model.ChecklistEntry
		order float64
	}
	var lines []line
	for _, o := range v.Obs {
		name, order := o.SpeciesCode, math.MaxFloat64
		if tx, ok := tax[o.SpeciesCode]; ok {
			name, order = tx.ComName, tx.TaxonOrder
		}
		count := o.HowManyStr
		if count == "" {
			count = "X"
		}
		lines = append(lines, line{model.ChecklistEntry{SpeciesCode: o.SpeciesCode, CommonName: name, Count: count}, order})
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].order < lines[j].order })
	species := make([]model.ChecklistEntry, len(lines))
	for i, l := range lines {
		species[i] = l.e
	}
	var dur *int
	if v.DurationHrs != nil {
		m := int(math.Round(*v.DurationHrs * 60))
		dur = &m
	}
	return &model.Checklist{DurationMinutes: dur, Complete: v.AllObsReported, Species: species}
}

func toChecklistObservation(f feedEntry, t time.Time, display string) model.Observation {
	return model.Observation{
		Source:   model.SourceEBirdChecklists,
		ID:       f.SubID,
		Observer: f.UserDisplayName,
		Location: model.Location{
			Name: f.Loc.Name, LocID: f.Loc.LocID, Lat: f.Loc.Lat, Lng: f.Loc.Lng,
			CountryCode:      f.Loc.CountryCode,
			Subnational1Code: f.Loc.Subnational1Code, Subnational1Name: f.Loc.Subnational1Name,
			Subnational2Code: f.Loc.Subnational2Code, Subnational2Name: f.Loc.Subnational2Name,
		},
		ObservedAt:      t,
		ObservedDisplay: display,
		ChecklistID:     f.SubID,
		URL:             "https://ebird.org/checklist/" + url.PathEscape(f.SubID),
		DedupKey:        f.SubID,
	}
}

func formatDuration(m *int) string {
	if m == nil || *m <= 0 {
		return ""
	}
	h, mm := *m/60, *m%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", mm)
	case mm == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %d min", h, mm)
	}
}

// maxSpeciesLines keeps the description readable; the rest are summarised.
const maxSpeciesLines = 60

// Format renders a checklist: location name, observer, date, duration,
// completeness, species count, and species with counts in taxonomic order.
func (c *Checklists) Format(o model.Observation) sink.Message {
	cl := o.Checklist
	if cl == nil {
		cl = &model.Checklist{}
	}
	var sb strings.Builder
	shown := 0
	for _, s := range cl.Species {
		entry := fmt.Sprintf("%s %s\n", s.Count, s.CommonName)
		if shown >= maxSpeciesLines || sb.Len()+len(entry) > sink.MaxDescription-40 {
			break
		}
		sb.WriteString(entry)
		shown++
	}
	if rest := len(cl.Species) - shown; rest > 0 {
		fmt.Fprintf(&sb, "…+%d more", rest)
	}
	// Checklist feeds are a county or a hotspot, so the county would be redundant.
	return sink.Message{
		Title:       o.Location.Name,
		URL:         o.URL,
		Description: strings.TrimRight(sb.String(), "\n"),
		Color:       ChecklistColor,
		Footer:      Attribution,
		Fields: []sink.Field{
			{Name: "Observer", Value: o.Observer, Inline: true},
			{Name: "Date/time", Value: o.ObservedDisplay, Inline: true},
			{Name: "Duration", Value: formatDuration(cl.DurationMinutes), Inline: true},
			{Name: "Complete?", Value: yesNo(cl.Complete), Inline: true},
			{Name: "Species", Value: fmt.Sprint(len(cl.Species)), Inline: true},
		},
	}
}

// Summary lists the locations of checklists over the per-poll cap.
func (c *Checklists) Summary(names []string, more int) sink.Message {
	return SummaryMessage("checklists", names, more, ChecklistColor)
}

package ebird

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// NotableColor is the green used by the original eBird Rarities Bot.
const NotableColor = 0x00ff00

// Attribution is the footer on every eBird post. The eBird API terms ask that eBird.org be
// credited as the source wherever its data is shown.
const Attribution = "Data: eBird.org"

// rawObservation is an eBird observation with detail=full.
type rawObservation struct {
	SpeciesCode      string  `json:"speciesCode"`
	ComName          string  `json:"comName"`
	SciName          string  `json:"sciName"`
	LocID            string  `json:"locId"`
	LocName          string  `json:"locName"`
	ObsDt            string  `json:"obsDt"`
	HowMany          *int    `json:"howMany"`
	Lat              float64 `json:"lat"`
	Lng              float64 `json:"lng"`
	ObsValid         bool    `json:"obsValid"`
	ObsReviewed      bool    `json:"obsReviewed"`
	LocationPrivate  bool    `json:"locationPrivate"`
	SubID            string  `json:"subId"`
	Subnational2Code string  `json:"subnational2Code"`
	Subnational2Name string  `json:"subnational2Name"`
	Subnational1Code string  `json:"subnational1Code"`
	Subnational1Name string  `json:"subnational1Name"`
	CountryCode      string  `json:"countryCode"`
	CountryName      string  `json:"countryName"`
	UserDisplayName  string  `json:"userDisplayName"`
	ObsID            string  `json:"obsId"`
	ChecklistID      string  `json:"checklistId"`
	HasRichMedia     bool    `json:"hasRichMedia"`
}

// ParseObsDate parses eBird's "2006-01-02 15:04" or date-only "2006-01-02".
func ParseObsDate(s string) (t time.Time, hasTime bool, err error) {
	if t, err := time.Parse("2006-01-02 15:04", s); err == nil {
		return t, true, nil
	}
	t, err = time.Parse("2006-01-02", s)
	return t, false, err
}

// obsDate is the date part of obsDt, tolerating short or odd values.
func obsDate(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// NotableDedupKey matches the original bot: one alert per species per county per state per day.
func NotableDedupKey(speciesCode, sub2Code, sub1Code, obsDt string) string {
	return speciesCode + "|" + sub2Code + "|" + sub1Code + "|" + obsDate(obsDt)
}

// toModel converts a raw observation for a subscription at the given region level.
func (r rawObservation) toModel(level RegionLevel) model.Observation {
	t, _, _ := ParseObsDate(r.ObsDt)
	o := model.Observation{
		Source:         model.SourceEBirdNotable,
		ID:             r.ObsID,
		CommonName:     r.ComName,
		ScientificName: r.SciName,
		SpeciesCode:    r.SpeciesCode,
		Count:          r.HowMany,
		Observer:       r.UserDisplayName,
		Location: model.Location{
			Name: r.LocName, LocID: r.LocID, Lat: r.Lat, Lng: r.Lng,
			CountryCode:      r.CountryCode,
			Subnational1Code: r.Subnational1Code, Subnational1Name: r.Subnational1Name,
			Subnational2Code: r.Subnational2Code, Subnational2Name: r.Subnational2Name,
		},
		ObservedAt:      t,
		ObservedDisplay: r.ObsDt,
		ChecklistID:     r.SubID,
		URL:             "https://ebird.org/checklist/" + url.PathEscape(r.SubID),
		Notable:         true,
		Confirmed:       r.ObsValid,
		DedupKey:        NotableDedupKey(r.SpeciesCode, r.Subnational2Code, r.Subnational1Code, r.ObsDt),
	}
	o.TitlePlace = TitlePlace(o.Location, level)
	return o
}

// Notable is the eBird notable observations source.
type Notable struct {
	Client *Client
}

// NewNotable returns the source.
func NewNotable(c *Client) *Notable { return &Notable{Client: c} }

// Type implements source.Source.
func (n *Notable) Type() string { return model.SourceEBirdNotable }

// Fetch returns yesterday-and-today's notable observations for a region, oldest first.
func (n *Notable) Fetch(ctx context.Context, q model.Query, _ int64) (source.Result, error) {
	region, level, err := ParseRegion(q.Region)
	if err != nil {
		return source.Result{}, err
	}
	var raw []rawObservation
	v := url.Values{"back": {"1"}, "detail": {"full"}}
	if err := n.Client.get(ctx, "/v2/data/obs/"+region+"/recent/notable", v, &raw); err != nil {
		return source.Result{}, err
	}
	obs := make([]model.Observation, 0, len(raw))
	for _, r := range raw {
		obs = append(obs, r.toModel(level))
	}
	sort.SliceStable(obs, func(i, j int) bool { return obs[i].ObservedDisplay < obs[j].ObservedDisplay })
	return source.Result{Observations: obs}, nil
}

// Validate checks the region syntax and that eBird knows it. Any region level is allowed.
func (n *Notable) Validate(ctx context.Context, q model.Query) (model.Query, error) {
	region, _, err := ParseRegion(q.Region)
	if err != nil {
		return q, err
	}
	if _, err := n.Client.RegionInfo(ctx, region); err != nil {
		return q, err
	}
	return model.Query{Region: region}, nil
}

// ValidateOffline checks syntax only (for import files).
func ValidateOffline(q model.Query) error {
	_, _, err := ParseRegion(q.Region)
	return err
}

// countyName is "Cook County" for US counties, otherwise the county-equivalent name.
func countyName(l model.Location) string {
	if l.Subnational2Name == "" {
		return ""
	}
	if l.CountryCode == "US" || strings.HasPrefix(l.Subnational2Code, "US-") {
		return l.Subnational2Name + " County"
	}
	return l.Subnational2Name
}

// TitlePlace is the place after the name in a notable title. It only says what the
// subscription doesn't already: the county for a state, county and state for a country,
// and nothing for a county or hotspot (the Location field still names the spot).
func TitlePlace(l model.Location, level RegionLevel) string {
	county := countyName(l)
	switch level {
	case LevelCountry:
		var parts []string
		for _, p := range []string{county, l.Subnational1Name} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) == 0 {
			return l.Name
		}
		return strings.Join(parts, ", ")
	case LevelSubnational1:
		if county == "" {
			return l.Name
		}
		return county
	default:
		return ""
	}
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

// Format renders the parity embed: green, "ComName | X County" (see TitlePlace), with
// Observer / Location / Date / Confirmed? / checklist link.
func (n *Notable) Format(o model.Observation) sink.Message {
	title := o.CommonName
	if o.TitlePlace != "" {
		title += " | " + o.TitlePlace
	}
	return sink.Message{
		Title:  title,
		Color:  NotableColor,
		Footer: Attribution,
		Fields: []sink.Field{
			{Name: "Observer", Value: o.Observer},
			{Name: "Location", Value: o.Location.Name},
			{Name: "Date", Value: o.ObservedDisplay},
			{Name: "Confirmed?", Value: yesNo(o.Confirmed)},
			{Name: "Check it out on eBird", Value: o.URL},
		},
	}
}

// Summary lists the species that didn't fit under the per-poll cap.
func (n *Notable) Summary(names []string, more int) sink.Message {
	return SummaryMessage("notable sightings", names, more, NotableColor)
}

// SummaryMessage builds an "…and N more" message listing unique names.
func SummaryMessage(what string, names []string, more int, color int) sink.Message {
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
	return sink.Message{
		Title:       fmt.Sprintf("…and %d more %s", more, what),
		Description: desc,
		Color:       color,
	}
}

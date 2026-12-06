// Package model holds the source-neutral types shared across the bot.
package model

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Source type identifiers.
const (
	SourceEBirdNotable    = "ebird-notable"
	SourceEBirdChecklists = "ebird-checklists"
	SourceINat            = "inat"
)

// Location describes where an observation was made.
type Location struct {
	Name             string  `json:"name,omitempty"`
	LocID            string  `json:"locId,omitempty"`
	Lat              float64 `json:"lat,omitempty"`
	Lng              float64 `json:"lng,omitempty"`
	CountryCode      string  `json:"countryCode,omitempty"`
	Subnational1Code string  `json:"subnational1Code,omitempty"`
	Subnational1Name string  `json:"subnational1Name,omitempty"`
	Subnational2Code string  `json:"subnational2Code,omitempty"`
	Subnational2Name string  `json:"subnational2Name,omitempty"`
}

// Observation is a normalized sighting (or, for the checklists feed, a checklist).
type Observation struct {
	Source         string    `json:"source"`
	ID             string    `json:"id"`
	CommonName     string    `json:"commonName,omitempty"`
	ScientificName string    `json:"scientificName,omitempty"`
	SpeciesCode    string    `json:"speciesCode,omitempty"`
	TaxonID        int64     `json:"taxonId,omitempty"`
	Count          *int      `json:"count,omitempty"`
	Observer       string    `json:"observer,omitempty"`
	Location       Location  `json:"location"`
	ObservedAt     time.Time `json:"observedAt"`
	// ObservedDisplay is the observation date/time as the source reported it,
	// used for display so formatting matches the source exactly.
	ObservedDisplay string   `json:"observedDisplay,omitempty"`
	ChecklistID     string   `json:"checklistId,omitempty"`
	URL             string   `json:"url,omitempty"`
	PhotoURLs       []string `json:"photoUrls,omitempty"`
	// PhotoAttribution credits the first photo, e.g. "(c) Ada L, some rights reserved (CC BY-NC)".
	PhotoAttribution string `json:"photoAttribution,omitempty"`
	Notable          bool   `json:"notable,omitempty"`
	Confirmed        bool   `json:"confirmed,omitempty"`
	QualityGrade     string `json:"qualityGrade,omitempty"`

	// TitlePlace is the place shown after the name in a title ("Cook County"), chosen by the
	// source for how wide the subscription is. Empty when the place would be redundant.
	TitlePlace string `json:"titlePlace,omitempty"`

	// DedupKey identifies the observation for "already posted" checks within a subscription.
	DedupKey string `json:"dedupKey"`

	// Checklist is set by the checklists feed.
	Checklist *Checklist `json:"checklist,omitempty"`
}

// Checklist holds the details of a single eBird checklist.
type Checklist struct {
	DurationMinutes *int             `json:"durationMinutes,omitempty"`
	Complete        bool             `json:"complete"`
	Species         []ChecklistEntry `json:"species"`
}

// ChecklistEntry is one species line on a checklist, in taxonomic order.
type ChecklistEntry struct {
	SpeciesCode string `json:"speciesCode"`
	CommonName  string `json:"commonName"`
	Count       string `json:"count"` // "X" for present-only
}

// Query is the canonical form of what a subscription asks a source for.
// Only the fields relevant to the source type are set.
type Query struct {
	Region    string `json:"region,omitempty" yaml:"region,omitempty"`       // eBird region or location (US-IL, US-IL-031, L123)
	PlaceID   int64  `json:"placeId,omitempty" yaml:"placeId,omitempty"`     // iNat place
	ProjectID string `json:"projectId,omitempty" yaml:"projectId,omitempty"` // iNat project (slug or numeric ID)
	TaxonID   int64  `json:"taxonId,omitempty" yaml:"taxonId,omitempty"`     // iNat taxon
}

// Key is a stable, canonical string for the query.
func (q Query) Key() string {
	var parts []string
	if q.Region != "" {
		parts = append(parts, "region="+q.Region)
	}
	if q.PlaceID != 0 {
		parts = append(parts, "place="+strconv.FormatInt(q.PlaceID, 10))
	}
	if q.ProjectID != "" {
		parts = append(parts, "project="+q.ProjectID)
	}
	if q.TaxonID != 0 {
		parts = append(parts, "taxon="+strconv.FormatInt(q.TaxonID, 10))
	}
	return strings.Join(parts, "&")
}

// String is a human-readable description of the query.
func (q Query) String() string {
	if k := q.Key(); k != "" {
		return k
	}
	return "(empty)"
}

// Status of a subscription.
type Status string

const (
	StatusActive Status = "active"
	StatusPaused Status = "paused"
)

// Well-known pause reasons.
const (
	PauseRemoved      = "removed"       // bot was removed from the guild
	PauseSendFailures = "send failures" // sends failed continuously for too long
	PauseByUser       = "paused"
)

// IgnoreSettings control which observations a subscription skips.
type IgnoreSettings struct {
	// List names an embedded ignore list (e.g. "us-il"), or "none".
	List string `json:"list" yaml:"list"`
	// Extra entries ignored in addition to the list (common names, species codes, or iNat taxon IDs).
	Extra []string `json:"extra,omitempty" yaml:"extraIgnore,omitempty"`
	// Unignore entries that are posted even if the list contains them.
	Unignore []string `json:"unignore,omitempty" yaml:"unignore,omitempty"`
}

// Subscription connects a source query to a Discord channel.
type Subscription struct {
	ID         string         `json:"id"`
	GuildID    string         `json:"guildId"`
	ChannelID  string         `json:"channelId"`
	SourceType string         `json:"sourceType"`
	Query      Query          `json:"query"`
	Ignore     IgnoreSettings `json:"ignore"`

	Status      Status     `json:"status"`
	PauseReason string     `json:"pauseReason,omitempty"`
	PausedAt    *time.Time `json:"pausedAt,omitempty"`

	// BaselinedAt is nil until the engine has recorded the current results as seen.
	BaselinedAt *time.Time `json:"baselinedAt,omitempty"`

	ConsecutiveFailures int        `json:"consecutiveFailures,omitempty"`
	FirstFailureAt      *time.Time `json:"firstFailureAt,omitempty"`
	LastSuccessAt       *time.Time `json:"lastSuccessAt,omitempty"`
	LastError           string     `json:"lastError,omitempty"`

	CreatedAt time.Time `json:"createdAt"`
	CreatedBy string    `json:"createdBy,omitempty"`
}

// Identity is what makes two subscriptions "the same": same channel, source type and query.
func (s *Subscription) Identity() string {
	return Identity(s.ChannelID, s.SourceType, s.Query)
}

// Identity builds an identity string.
func Identity(channelID, sourceType string, q Query) string {
	return channelID + "|" + sourceType + "|" + q.Key()
}

// GroupKey identifies a fetch shared across subscriptions.
func (s *Subscription) GroupKey() string {
	return GroupKey(s.SourceType, s.Query)
}

// GroupKey builds a fetch-group key.
func GroupKey(sourceType string, q Query) string {
	return sourceType + "|" + q.Key()
}

// Describe is a short human description, e.g. "ebird-notable US-IL".
func (s *Subscription) Describe() string {
	return fmt.Sprintf("%s %s", s.SourceType, s.Query.String())
}

// Guild is an allowlist entry.
type Guild struct {
	ID              string    `json:"id" yaml:"id"`
	AllowedAt       time.Time `json:"allowedAt" yaml:"allowedAt"`
	AllowedBy       string    `json:"allowedBy,omitempty" yaml:"allowedBy,omitempty"`
	SubscriptionCap int       `json:"subscriptionCap,omitempty" yaml:"subscriptionCap,omitempty"` // 0 = default
	Note            string    `json:"note,omitempty" yaml:"note,omitempty"`
}

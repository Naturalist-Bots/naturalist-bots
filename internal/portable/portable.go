// Package portable converts subscriptions and allowlist entries to and from YAML,
// for git-friendly backups (export) and bulk changes (import).
package portable

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

var snowflake = regexp.MustCompile(`^\d{1,22}$`)

// File is the YAML document.
type File struct {
	Guilds        []model.Guild  `yaml:"guilds,omitempty"`
	Subscriptions []Subscription `yaml:"subscriptions"`
}

// Subscription is the portable form: options only, no runtime state.
type Subscription struct {
	ID          string               `yaml:"id,omitempty"`
	Guild       string               `yaml:"guild"`
	Channel     string               `yaml:"channel"`
	Source      string               `yaml:"source"`
	Query       model.Query          `yaml:"query"`
	Ignore      model.IgnoreSettings `yaml:"ignore"`
	Status      model.Status         `yaml:"status,omitempty"`
	PauseReason string               `yaml:"pauseReason,omitempty"`
	Note        string               `yaml:"note,omitempty"`
}

func (s Subscription) identity() string { return model.Identity(s.Channel, s.Source, s.Query) }

func (s Subscription) toModel() model.Subscription {
	return model.Subscription{
		ID: s.ID, GuildID: s.Guild, ChannelID: s.Channel, SourceType: s.Source,
		Query: s.Query, Ignore: s.Ignore, Status: s.Status, PauseReason: s.PauseReason,
	}
}

func fromModel(m *model.Subscription) Subscription {
	ps := Subscription{
		ID: m.ID, Guild: m.GuildID, Channel: m.ChannelID, Source: m.SourceType,
		Query: m.Query, Ignore: m.Ignore, Status: m.Status,
	}
	if m.Status == model.StatusPaused {
		ps.PauseReason = m.PauseReason
	}
	return ps
}

// Read parses a file, rejecting unknown fields.
func Read(r io.Reader) (File, error) {
	var f File
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return f, nil
		}
		return f, err
	}
	return f, nil
}

// Validate checks a file for structural problems. validQuery, if non-nil, checks each query
// without network access (e.g. eBird region syntax).
func (f File) Validate(validQuery func(sourceType string, q model.Query) error) error {
	seen := map[string]int{}
	for i, s := range f.Subscriptions {
		where := fmt.Sprintf("subscriptions[%d]", i)
		if s.Guild == "" || s.Channel == "" || s.Source == "" {
			return fmt.Errorf("%s: guild, channel and source are required", where)
		}
		if !snowflake.MatchString(s.Guild) || !snowflake.MatchString(s.Channel) {
			return fmt.Errorf("%s: guild and channel must be numeric Discord IDs", where)
		}
		if s.Status != "" && s.Status != model.StatusActive && s.Status != model.StatusPaused {
			return fmt.Errorf("%s: status must be active or paused", where)
		}
		if validQuery != nil {
			if err := validQuery(s.Source, s.Query); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
		if j, dup := seen[s.identity()]; dup {
			return fmt.Errorf("%s duplicates subscriptions[%d] (same channel, source and query)", where, j)
		}
		seen[s.identity()] = i
	}
	gseen := map[string]bool{}
	for i, g := range f.Guilds {
		if !snowflake.MatchString(g.ID) {
			return fmt.Errorf("guilds[%d]: id must be a numeric Discord ID", i)
		}
		if gseen[g.ID] {
			return fmt.Errorf("guilds[%d]: duplicate id %s", i, g.ID)
		}
		gseen[g.ID] = true
	}
	return nil
}

// Export writes all subscriptions and allowlist entries as stable, sorted YAML.
func Export(ctx context.Context, svc *subs.Service, w io.Writer) error {
	all, err := svc.List(ctx)
	if err != nil {
		return err
	}
	guilds, err := svc.ListGuilds(ctx)
	if err != nil {
		return err
	}
	var f File
	for _, s := range all {
		f.Subscriptions = append(f.Subscriptions, fromModel(s))
	}
	sort.SliceStable(f.Subscriptions, func(i, j int) bool {
		a, b := f.Subscriptions[i], f.Subscriptions[j]
		if a.Guild != b.Guild {
			return a.Guild < b.Guild
		}
		if a.Channel != b.Channel {
			return a.Channel < b.Channel
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Query.Key() < b.Query.Key()
	})
	for i := range guilds {
		guilds[i].AllowedAt = guilds[i].AllowedAt.UTC()
	}
	sort.Slice(guilds, func(i, j int) bool { return guilds[i].ID < guilds[j].ID })
	f.Guilds = guilds
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return err
	}
	return enc.Close()
}

// Change is one line of an import diff.
type Change struct {
	Kind   string // create, update, prune, allow
	Detail string
}

func (c Change) String() string { return fmt.Sprintf("%-7s %s", c.Kind, c.Detail) }

// Diff is what an import would do.
type Diff struct {
	Changes   []Change
	Unchanged int
	// Untouched counts existing subscriptions missing from the file (pruned only with --prune).
	Untouched int
}

// Empty reports whether the import would change nothing.
func (d Diff) Empty() bool { return len(d.Changes) == 0 }

func describe(s Subscription) string {
	return fmt.Sprintf("guild=%s channel=%s %s %s", s.Guild, s.Channel, s.Source, s.Query.String())
}

// Plan computes the diff without writing anything.
func Plan(ctx context.Context, svc *subs.Service, f File, prune bool) (Diff, error) {
	var d Diff
	existing, err := svc.List(ctx)
	if err != nil {
		return d, err
	}
	byIdentity := map[string]*model.Subscription{}
	for _, s := range existing {
		byIdentity[s.Identity()] = s
	}
	inFile := map[string]bool{}
	for _, s := range f.Subscriptions {
		inFile[s.identity()] = true
		cur, ok := byIdentity[s.identity()]
		if !ok {
			d.Changes = append(d.Changes, Change{"create", describe(s)})
			continue
		}
		var diffs []string
		want := s.toModel()
		if want.Status == "" {
			want.Status = model.StatusActive
		}
		if cur.GuildID != want.GuildID {
			diffs = append(diffs, fmt.Sprintf("guild %s→%s", cur.GuildID, want.GuildID))
		}
		if fmt.Sprint(cur.Ignore) != fmt.Sprint(want.Ignore) {
			diffs = append(diffs, fmt.Sprintf("ignore %+v→%+v", cur.Ignore, want.Ignore))
		}
		if cur.Status != want.Status {
			diffs = append(diffs, fmt.Sprintf("status %s→%s", cur.Status, want.Status))
		}
		if len(diffs) == 0 {
			d.Unchanged++
			continue
		}
		d.Changes = append(d.Changes, Change{"update", describe(s) + ": " + strings.Join(diffs, ", ")})
	}
	for _, s := range existing {
		if inFile[s.Identity()] {
			continue
		}
		if prune {
			d.Changes = append(d.Changes, Change{"prune", describe(fromModel(s)) + " id=" + s.ID})
		} else {
			d.Untouched++
		}
	}
	for _, g := range f.Guilds {
		cur, err := svc.GetGuild(ctx, g.ID)
		if err != nil {
			return d, err
		}
		if cur == nil {
			d.Changes = append(d.Changes, Change{"allow", "guild=" + g.ID})
		}
	}
	return d, nil
}

// Apply performs the import. Subscriptions missing from the file are deleted only if prune is set.
// Allowlist entries in the file are added if missing; existing entries are left alone.
func Apply(ctx context.Context, svc *subs.Service, f File, prune bool, by string) (Diff, error) {
	d, err := Plan(ctx, svc, f, prune)
	if err != nil {
		return d, err
	}
	for _, s := range f.Subscriptions {
		if _, _, err := svc.ImportSubscription(ctx, s.toModel()); err != nil {
			return d, fmt.Errorf("%s: %w", describe(s), err)
		}
	}
	if prune {
		inFile := map[string]bool{}
		for _, s := range f.Subscriptions {
			inFile[s.identity()] = true
		}
		existing, err := svc.List(ctx)
		if err != nil {
			return d, err
		}
		for _, s := range existing {
			if !inFile[s.Identity()] {
				if err := svc.Delete(ctx, s.ID); err != nil {
					return d, err
				}
			}
		}
	}
	for _, g := range f.Guilds {
		cur, err := svc.GetGuild(ctx, g.ID)
		if err != nil {
			return d, err
		}
		if cur != nil {
			continue
		}
		who := g.AllowedBy
		if who == "" {
			who = by
		}
		if _, _, err := svc.AllowGuild(ctx, g.ID, who, g.SubscriptionCap); err != nil {
			return d, err
		}
	}
	return d, nil
}

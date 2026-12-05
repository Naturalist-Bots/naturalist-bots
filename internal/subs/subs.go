// Package subs owns subscriptions and the guild allowlist. It is the only writer of
// sub/ and guild/ keys; all changes are serialised through one mutex and use
// read-modify-write so concurrent Discord handlers and the poll loop can't clobber
// each other (or resurrect a deleted subscription).
package subs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

// Errors returned by the service.
var (
	ErrNotFound   = errors.New("subscription not found")
	ErrCapReached = errors.New("subscription limit reached for this server")
	ErrNotAllowed = errors.New("server is not enabled")
)

// DefaultGuildCap is the subscription cap when a guild has no override.
const DefaultGuildCap = 10

// Service manages subscriptions and guild allowlist entries.
type Service struct {
	store    store.Store
	mu       sync.Mutex
	Now      func() time.Time
	GuildCap int // default per-guild cap
}

// New creates a service.
func New(s store.Store) *Service {
	return &Service{store: s, Now: time.Now, GuildCap: DefaultGuildCap}
}

func subKey(id string) string     { return store.PrefixSub + id }
func guildKey(id string) string   { return store.PrefixGuild + id }
func (s *Service) now() time.Time { return s.Now().UTC() }

// Get returns a subscription by ID.
func (s *Service) Get(ctx context.Context, id string) (*model.Subscription, error) {
	sub, err := store.GetJSON[model.Subscription](ctx, s.store, subKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// GetInGuild returns a subscription only if it belongs to guildID. Use this for any
// user-supplied ID: autocomplete is only a suggestion.
func (s *Service) GetInGuild(ctx context.Context, guildID, id string) (*model.Subscription, error) {
	sub, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.GuildID != guildID {
		return nil, ErrNotFound
	}
	return sub, nil
}

// List returns all subscriptions sorted by guild, channel, then creation time.
func (s *Service) List(ctx context.Context) ([]*model.Subscription, error) {
	all, err := store.ListJSON[model.Subscription](ctx, s.store, store.PrefixSub)
	if err != nil {
		return nil, err
	}
	out := make([]*model.Subscription, len(all))
	for i := range all {
		out[i] = &all[i]
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.GuildID != b.GuildID {
			return a.GuildID < b.GuildID
		}
		if a.ChannelID != b.ChannelID {
			return a.ChannelID < b.ChannelID
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out, nil
}

// ListGuild returns a guild's subscriptions.
func (s *Service) ListGuild(ctx context.Context, guildID string) ([]*model.Subscription, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []*model.Subscription
	for _, sub := range all {
		if sub.GuildID == guildID {
			out = append(out, sub)
		}
	}
	return out, nil
}

// FindByIdentity returns the subscription with the given identity, or nil.
func (s *Service) FindByIdentity(ctx context.Context, channelID, sourceType string, q model.Query) (*model.Subscription, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	want := model.Identity(channelID, sourceType, q)
	for _, sub := range all {
		if sub.Identity() == want {
			return sub, nil
		}
	}
	return nil, nil
}

// UpsertRequest describes a subscription to create or update.
type UpsertRequest struct {
	GuildID    string
	ChannelID  string
	SourceType string
	Query      model.Query
	Ignore     model.IgnoreSettings
	CreatedBy  string
	// EnforceCap applies the guild's subscription cap when creating.
	EnforceCap bool
}

// UpsertResult says what Upsert did.
type UpsertResult struct {
	Sub      *model.Subscription
	Created  bool
	Resumed  bool // was paused, now active (and needs a new baseline)
	Modified bool // options changed on an existing subscription
}

// Upsert creates a subscription, or updates the options of the existing one with the
// same identity. A paused subscription is resumed and its baseline cleared.
func (s *Service) Upsert(ctx context.Context, req UpsertRequest) (UpsertResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.FindByIdentity(ctx, req.ChannelID, req.SourceType, req.Query)
	if err != nil {
		return UpsertResult{}, err
	}
	if existing != nil {
		var res UpsertResult
		found, err := store.UpdateJSON(ctx, s.store, subKey(existing.ID), func(sub *model.Subscription) error {
			if !ignoreEqual(sub.Ignore, req.Ignore) {
				sub.Ignore = req.Ignore
				res.Modified = true
			}
			if sub.Status != model.StatusActive {
				activate(sub)
				res.Resumed = true
			}
			res.Sub = sub
			return nil
		})
		if err != nil {
			return UpsertResult{}, err
		}
		if !found {
			return UpsertResult{}, ErrNotFound
		}
		return res, nil
	}

	if req.EnforceCap {
		n, err := s.countGuild(ctx, req.GuildID)
		if err != nil {
			return UpsertResult{}, err
		}
		limit, err := s.capFor(ctx, req.GuildID)
		if err != nil {
			return UpsertResult{}, err
		}
		if n >= limit {
			return UpsertResult{}, fmt.Errorf("%w (%d)", ErrCapReached, limit)
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return UpsertResult{}, err
	}
	sub := &model.Subscription{
		ID:         id.String(),
		GuildID:    req.GuildID,
		ChannelID:  req.ChannelID,
		SourceType: req.SourceType,
		Query:      req.Query,
		Ignore:     req.Ignore,
		Status:     model.StatusActive,
		CreatedAt:  s.now(),
		CreatedBy:  req.CreatedBy,
	}
	if err := store.PutJSON(ctx, s.store, subKey(sub.ID), sub, 0); err != nil {
		return UpsertResult{}, err
	}
	return UpsertResult{Sub: sub, Created: true}, nil
}

func ignoreEqual(a, b model.IgnoreSettings) bool {
	return a.List == b.List && strSliceEqual(a.Extra, b.Extra) && strSliceEqual(a.Unignore, b.Unignore)
}

func strSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// activate marks a subscription active and clears its baseline so the engine
// records current results as seen before posting anything.
func activate(sub *model.Subscription) {
	sub.Status = model.StatusActive
	sub.PauseReason = ""
	sub.PausedAt = nil
	sub.BaselinedAt = nil
	sub.ConsecutiveFailures = 0
	sub.FirstFailureAt = nil
	sub.LastError = ""
}

func (s *Service) countGuild(ctx context.Context, guildID string) (int, error) {
	subs, err := s.ListGuild(ctx, guildID)
	return len(subs), err
}

func (s *Service) capFor(ctx context.Context, guildID string) (int, error) {
	g, err := s.GetGuild(ctx, guildID)
	if err != nil {
		return 0, err
	}
	if g != nil && g.SubscriptionCap > 0 {
		return g.SubscriptionCap, nil
	}
	if s.GuildCap > 0 {
		return s.GuildCap, nil
	}
	return DefaultGuildCap, nil
}

// Delete removes a subscription and its seen keys.
func (s *Service) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteLocked(ctx, id)
}

func (s *Service) deleteLocked(ctx context.Context, id string) error {
	if err := s.store.Delete(ctx, subKey(id)); err != nil {
		return err
	}
	return store.DeletePrefix(ctx, s.store, store.SeenPrefix(id))
}

// Modify applies fn to an existing subscription. It returns ErrNotFound if the
// subscription was deleted (so callers can never resurrect it).
func (s *Service) Modify(ctx context.Context, id string, fn func(sub *model.Subscription) error) (*model.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modifyLocked(ctx, id, fn)
}

func (s *Service) modifyLocked(ctx context.Context, id string, fn func(sub *model.Subscription) error) (*model.Subscription, error) {
	var out *model.Subscription
	found, err := store.UpdateJSON(ctx, s.store, subKey(id), func(sub *model.Subscription) error {
		if err := fn(sub); err != nil {
			return err
		}
		out = sub
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	return out, nil
}

// Pause pauses a subscription with a reason.
func (s *Service) Pause(ctx context.Context, id, reason string) (*model.Subscription, error) {
	now := s.now()
	return s.Modify(ctx, id, func(sub *model.Subscription) error {
		pause(sub, reason, now)
		return nil
	})
}

func pause(sub *model.Subscription, reason string, now time.Time) {
	sub.Status = model.StatusPaused
	sub.PauseReason = reason
	sub.PausedAt = &now
}

// Resume makes a subscription active again with a fresh baseline.
func (s *Service) Resume(ctx context.Context, id string) (*model.Subscription, error) {
	return s.Modify(ctx, id, func(sub *model.Subscription) error {
		activate(sub)
		return nil
	})
}

// MarkBaselined records that the engine baselined the subscription.
func (s *Service) MarkBaselined(ctx context.Context, id string, at time.Time) error {
	_, err := s.Modify(ctx, id, func(sub *model.Subscription) error {
		sub.BaselinedAt = &at
		return nil
	})
	return err
}

// RecordSuccess resets failure tracking after a successful poll.
func (s *Service) RecordSuccess(ctx context.Context, id string) error {
	now := s.now()
	_, err := s.Modify(ctx, id, func(sub *model.Subscription) error {
		sub.ConsecutiveFailures = 0
		sub.FirstFailureAt = nil
		sub.LastSuccessAt = &now
		sub.LastError = ""
		return nil
	})
	return err
}

// RecordFailure counts a failed poll. If failures have continued for pauseAfter, the
// subscription is paused with reason "send failures"; paused reports whether that happened.
func (s *Service) RecordFailure(ctx context.Context, id string, cause error, pauseAfter time.Duration) (paused bool, err error) {
	now := s.now()
	_, err = s.Modify(ctx, id, func(sub *model.Subscription) error {
		sub.ConsecutiveFailures++
		if sub.FirstFailureAt == nil {
			sub.FirstFailureAt = &now
		}
		if cause != nil {
			sub.LastError = cause.Error()
		}
		if pauseAfter > 0 && now.Sub(*sub.FirstFailureAt) >= pauseAfter && sub.Status == model.StatusActive {
			pause(sub, model.PauseSendFailures, now)
			paused = true
		}
		return nil
	})
	return paused, err
}

// SetIgnore replaces a subscription's ignore settings.
func (s *Service) SetIgnore(ctx context.Context, id string, fn func(ig *model.IgnoreSettings)) (*model.Subscription, error) {
	return s.Modify(ctx, id, func(sub *model.Subscription) error {
		fn(&sub.Ignore)
		return nil
	})
}

// --- guild allowlist ---

// GetGuild returns a guild allowlist entry, or nil if the guild isn't allowed.
func (s *Service) GetGuild(ctx context.Context, guildID string) (*model.Guild, error) {
	g, err := store.GetJSON[model.Guild](ctx, s.store, guildKey(guildID))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// IsAllowed reports whether a guild is on the allowlist.
func (s *Service) IsAllowed(ctx context.Context, guildID string) (bool, error) {
	g, err := s.GetGuild(ctx, guildID)
	return g != nil, err
}

// ListGuilds returns all allowlist entries.
func (s *Service) ListGuilds(ctx context.Context) ([]model.Guild, error) {
	return store.ListJSON[model.Guild](ctx, s.store, store.PrefixGuild)
}

// AllowGuild adds or updates an allowlist entry. Newly allowed guilds have every
// active subscription's baseline cleared so nothing from the backlog is posted.
// It returns the IDs of subscriptions that now need a baseline.
func (s *Service) AllowGuild(ctx context.Context, guildID, by string, capOverride int) (newlyAllowed bool, rebaseline []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.GetGuild(ctx, guildID)
	if err != nil {
		return false, nil, err
	}
	g := model.Guild{ID: guildID, AllowedAt: s.now(), AllowedBy: by, SubscriptionCap: capOverride}
	if existing != nil {
		g.AllowedAt = existing.AllowedAt
		g.AllowedBy = existing.AllowedBy
		g.Note = existing.Note
		if capOverride == 0 {
			g.SubscriptionCap = existing.SubscriptionCap
		}
	}
	if err := store.PutJSON(ctx, s.store, guildKey(guildID), g, 0); err != nil {
		return false, nil, err
	}
	if existing != nil {
		return false, nil, nil
	}
	subs, err := s.ListGuild(ctx, guildID)
	if err != nil {
		return true, nil, err
	}
	for _, sub := range subs {
		if sub.Status != model.StatusActive {
			continue
		}
		if _, err := s.modifyLocked(ctx, sub.ID, func(x *model.Subscription) error {
			x.BaselinedAt = nil
			return nil
		}); err != nil && !errors.Is(err, ErrNotFound) {
			return true, rebaseline, err
		}
		rebaseline = append(rebaseline, sub.ID)
	}
	return true, rebaseline, nil
}

// PutGuild writes an allowlist entry as-is (used by import). It does not clear baselines;
// imported subscriptions are new and therefore un-baselined already.
func (s *Service) PutGuild(ctx context.Context, g model.Guild) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return store.PutJSON(ctx, s.store, guildKey(g.ID), g, 0)
}

// RevokeGuild removes a guild from the allowlist. Its subscriptions are kept but ignored.
func (s *Service) RevokeGuild(ctx context.Context, guildID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Delete(ctx, guildKey(guildID))
}

// PauseGuild pauses every active subscription in a guild with the given reason.
func (s *Service) PauseGuild(ctx context.Context, guildID, reason string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs, err := s.ListGuild(ctx, guildID)
	if err != nil {
		return 0, err
	}
	now := s.now()
	n := 0
	for _, sub := range subs {
		if sub.Status != model.StatusActive {
			continue
		}
		if _, err := s.modifyLocked(ctx, sub.ID, func(x *model.Subscription) error {
			pause(x, reason, now)
			return nil
		}); err != nil && !errors.Is(err, ErrNotFound) {
			return n, err
		}
		n++
	}
	return n, nil
}

// ResumeGuild resumes a guild's subscriptions paused with the given reason.
// It returns the IDs resumed (each needs a baseline).
func (s *Service) ResumeGuild(ctx context.Context, guildID, reason string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs, err := s.ListGuild(ctx, guildID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, sub := range subs {
		if sub.Status != model.StatusPaused || sub.PauseReason != reason {
			continue
		}
		if _, err := s.modifyLocked(ctx, sub.ID, func(x *model.Subscription) error {
			activate(x)
			return nil
		}); err != nil && !errors.Is(err, ErrNotFound) {
			return ids, err
		}
		ids = append(ids, sub.ID)
	}
	return ids, nil
}

// ReconcileGuilds pauses (as removed) active subscriptions whose guild isn't in present.
// It's called on READY to catch removals that happened while the bot was offline.
func (s *Service) ReconcileGuilds(ctx context.Context, present map[string]bool) ([]string, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var paused []string
	for _, sub := range all {
		if present[sub.GuildID] || seen[sub.GuildID] {
			continue
		}
		seen[sub.GuildID] = true
		n, err := s.PauseGuild(ctx, sub.GuildID, model.PauseRemoved)
		if err != nil {
			return paused, err
		}
		if n > 0 {
			paused = append(paused, sub.GuildID)
		}
	}
	return paused, nil
}

// PurgeRemoved deletes subscriptions that have been paused as "removed" for longer than age.
func (s *Service) PurgeRemoved(ctx context.Context, age time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.List(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := s.now().Add(-age)
	n := 0
	for _, sub := range all {
		if sub.Status == model.StatusPaused && sub.PauseReason == model.PauseRemoved &&
			sub.PausedAt != nil && sub.PausedAt.Before(cutoff) {
			if err := s.deleteLocked(ctx, sub.ID); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// ImportSubscription upserts a subscription from an import file. New subscriptions keep the
// given ID if set (so exports round-trip) and start un-baselined. Existing ones (same identity)
// get their options overwritten; seen keys and cursors are untouched.
func (s *Service) ImportSubscription(ctx context.Context, in model.Subscription) (created bool, changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.FindByIdentity(ctx, in.ChannelID, in.SourceType, in.Query)
	if err != nil {
		return false, false, err
	}
	if existing != nil {
		_, err := s.modifyLocked(ctx, existing.ID, func(sub *model.Subscription) error {
			if !ignoreEqual(sub.Ignore, in.Ignore) || sub.GuildID != in.GuildID {
				changed = true
			}
			sub.Ignore = in.Ignore
			sub.GuildID = in.GuildID
			if in.Status == model.StatusPaused && sub.Status == model.StatusActive {
				pause(sub, nonEmpty(in.PauseReason, model.PauseByUser), s.now())
				changed = true
			} else if in.Status == model.StatusActive && sub.Status == model.StatusPaused {
				activate(sub)
				changed = true
			}
			return nil
		})
		return false, changed, err
	}
	sub := in
	if sub.ID == "" {
		id, err := uuid.NewV7()
		if err != nil {
			return false, false, err
		}
		sub.ID = id.String()
	} else if ok, err := store.Exists(ctx, s.store, subKey(sub.ID)); err != nil {
		return false, false, err
	} else if ok {
		return false, false, fmt.Errorf("subscription ID %s already exists with a different identity", sub.ID)
	}
	if sub.Status == "" {
		sub.Status = model.StatusActive
	}
	if sub.Status == model.StatusPaused && sub.PausedAt == nil {
		now := s.now()
		sub.PausedAt = &now
	}
	sub.BaselinedAt = nil
	sub.ConsecutiveFailures = 0
	sub.FirstFailureAt = nil
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = s.now()
	}
	if err := store.PutJSON(ctx, s.store, subKey(sub.ID), &sub, 0); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

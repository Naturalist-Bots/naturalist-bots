// Package engine runs the poll loop:
// group → fetch → baseline-or-filter → dedup → format → send → mark seen.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

// Ignorer decides whether an observation is filtered out for a subscription.
type Ignorer interface {
	Ignored(settings model.IgnoreSettings, o model.Observation) bool
}

// Defaults.
const (
	DefaultMaxPostsPerPoll   = 25
	DefaultSeenTTL           = 7 * 24 * time.Hour
	DefaultFailurePauseAfter = 24 * time.Hour
	DefaultRemovedPurgeAfter = 30 * 24 * time.Hour
)

// Engine polls sources and posts new observations.
type Engine struct {
	Subs    *subs.Service
	Store   store.Store
	Sources source.Registry
	Sink    sink.Sink
	Ignore  Ignorer
	Log     *slog.Logger
	Now     func() time.Time
	// Heartbeat, if set, is called after every completed poll loop.
	Heartbeat func(ctx context.Context) error

	MaxPostsPerPoll   int
	SeenTTL           time.Duration
	FailurePauseAfter time.Duration
	RemovedPurgeAfter time.Duration

	mu sync.Mutex // serialises polls and baselines
}

// New creates an engine with default settings.
func New(sv *subs.Service, st store.Store, sources source.Registry, sk sink.Sink, ig Ignorer, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{
		Subs: sv, Store: st, Sources: sources, Sink: sk, Ignore: ig, Log: log, Now: time.Now,
		MaxPostsPerPoll:   DefaultMaxPostsPerPoll,
		SeenTTL:           DefaultSeenTTL,
		FailurePauseAfter: DefaultFailurePauseAfter,
		RemovedPurgeAfter: DefaultRemovedPurgeAfter,
	}
}

// Stats summarise one poll.
type Stats struct {
	Groups      int
	GroupErrors int
	Baselined   int
	Posted      int
	Dropped     int
	Paused      int
	Failed      int
}

// cursorRecord trails by one poll: Fetch is the max ID from two polls ago (what we
// fetch above), Pending is the max ID from the last poll.
type cursorRecord struct {
	Fetch   int64 `json:"fetch"`
	Pending int64 `json:"pending"`
}

func cursorKey(groupKey string) string { return store.PrefixCursor + groupKey }

// PollOnce runs one poll over subscriptions of the given source types (all if none given).
func (e *Engine) PollOnce(ctx context.Context, types ...string) (Stats, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	var st Stats
	all, err := e.Subs.List(ctx)
	if err != nil {
		return st, fmt.Errorf("list subscriptions: %w", err)
	}
	want := map[string]bool{}
	for _, t := range types {
		want[t] = true
	}
	allowed := map[string]bool{}
	groups := map[string][]*model.Subscription{}
	for _, sub := range all {
		if sub.Status != model.StatusActive {
			continue
		}
		if len(want) > 0 && !want[sub.SourceType] {
			continue
		}
		if _, ok := e.Sources.Get(sub.SourceType); !ok {
			continue
		}
		ok, seen := allowed[sub.GuildID]
		if !seen {
			ok, err = e.Subs.IsAllowed(ctx, sub.GuildID)
			if err != nil {
				return st, err
			}
			allowed[sub.GuildID] = ok
		}
		if !ok {
			continue
		}
		groups[sub.GroupKey()] = append(groups[sub.GroupKey()], sub)
	}

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	bulk := func(gk string) bool {
		src, _ := e.Sources.Get(groups[gk][0].SourceType)
		b, ok := src.(source.Bulk)
		return ok && b.Bulk()
	}
	sort.Slice(keys, func(i, j int) bool {
		if bi, bj := bulk(keys[i]), bulk(keys[j]); bi != bj {
			return bj
		}
		return keys[i] < keys[j]
	})

	for _, gk := range keys {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		st.Groups++
		e.pollGroup(ctx, gk, groups[gk], &st)
	}

	if e.RemovedPurgeAfter > 0 {
		if n, err := e.Subs.PurgeRemoved(ctx, e.RemovedPurgeAfter); err != nil {
			e.Log.Error("purge removed subscriptions", "err", err)
		} else if n > 0 {
			e.Log.Info("purged subscriptions of servers that removed the bot", "count", n)
		}
	}
	if err := e.Store.Sweep(ctx); err != nil {
		e.Log.Error("sweep expired keys", "err", err)
	}

	e.Log.Info("poll complete", "types", types, "groups", st.Groups, "groupErrors", st.GroupErrors,
		"baselined", st.Baselined, "posted", st.Posted, "dropped", st.Dropped, "paused", st.Paused, "failed", st.Failed)

	if e.Heartbeat != nil {
		if err := e.Heartbeat(ctx); err != nil {
			e.Log.Warn("heartbeat failed", "err", err)
		}
	}
	return st, nil
}

func (e *Engine) pollGroup(ctx context.Context, gk string, group []*model.Subscription, st *Stats) {
	src, _ := e.Sources.Get(group[0].SourceType)
	q := group[0].Query
	log := e.Log.With("group", gk)

	var cursor *cursorRecord
	cursored, isCursored := src.(source.Cursored)
	if isCursored {
		rec, err := store.GetJSON[cursorRecord](ctx, e.Store, cursorKey(gk))
		switch {
		case errors.Is(err, store.ErrNotFound):
			// No cursor: start from now. Everything up to the current max is old, so
			// every subscription in the group is effectively baselined.
			max, err := cursored.InitCursor(ctx, q)
			if err != nil {
				st.GroupErrors++
				log.Error("init cursor failed; skipping group", "err", err)
				return
			}
			if err := store.PutJSON(ctx, e.Store, cursorKey(gk), cursorRecord{Fetch: max, Pending: max}, 0); err != nil {
				log.Error("save cursor", "err", err)
				return
			}
			for _, sub := range group {
				if sub.BaselinedAt == nil {
					e.markBaselined(ctx, sub, st)
				}
			}
			return
		case err != nil:
			st.GroupErrors++
			log.Error("load cursor", "err", err)
			return
		}
		cursor = &rec
	}

	var from int64
	if cursor != nil {
		from = cursor.Fetch
	}
	res, err := src.Fetch(ctx, q, from)
	if err != nil {
		st.GroupErrors++
		log.Error("fetch failed; skipping group", "err", err)
		return
	}

	allOK := true
	for _, sub := range group {
		if !e.processSub(ctx, src, sub, res, st) {
			allOK = false
		}
	}

	if cursor != nil {
		if !allOK {
			log.Info("cursor held back: a subscription on this query is failing")
			return
		}
		next := cursorRecord{Fetch: cursor.Pending, Pending: maxInt64(cursor.Pending, res.MaxCursor)}
		if err := store.PutJSON(ctx, e.Store, cursorKey(gk), next, 0); err != nil {
			log.Error("save cursor", "err", err)
		}
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (e *Engine) markBaselined(ctx context.Context, sub *model.Subscription, st *Stats) {
	if err := e.Subs.MarkBaselined(ctx, sub.ID, e.Now().UTC()); err != nil {
		if !errors.Is(err, subs.ErrNotFound) {
			e.Log.Error("mark baselined", "sub", sub.ID, "err", err)
		}
		return
	}
	st.Baselined++
	e.Log.Info("baselined subscription", "sub", sub.ID, "query", sub.Describe())
}

func (e *Engine) markSeen(ctx context.Context, subID, key string) {
	if err := e.Store.Put(ctx, store.SeenKey(subID, key), []byte("1"), e.SeenTTL); err != nil {
		e.Log.Error("mark seen", "sub", subID, "key", key, "err", err)
	}
}

func (e *Engine) isSeen(ctx context.Context, subID, key string) bool {
	ok, err := store.Exists(ctx, e.Store, store.SeenKey(subID, key))
	if err != nil {
		e.Log.Error("check seen", "sub", subID, "err", err)
		return true // fail closed: don't risk reposting
	}
	return ok
}

// processSub handles one subscription's share of a fetch. It returns true if the
// subscription is "settled" for cursor purposes: everything sent, or it's paused/gone.
func (e *Engine) processSub(ctx context.Context, src source.Source, stale *model.Subscription, res source.Result, st *Stats) bool {
	// Re-read: the subscription may have been deleted or paused since the poll began.
	sub, err := e.Subs.Get(ctx, stale.ID)
	if errors.Is(err, subs.ErrNotFound) {
		return true
	}
	if err != nil {
		e.Log.Error("reload subscription", "sub", stale.ID, "err", err)
		return false
	}
	if sub.Status != model.StatusActive {
		return true
	}
	log := e.Log.With("sub", sub.ID, "guild", sub.GuildID, "channel", sub.ChannelID)

	if sub.BaselinedAt == nil {
		for _, o := range res.Observations {
			e.markSeen(ctx, sub.ID, o.DedupKey)
		}
		e.markBaselined(ctx, sub, st)
		return true
	}

	var fresh []model.Observation
	batch := map[string]bool{}
	for _, o := range res.Observations {
		if batch[o.DedupKey] {
			continue
		}
		if e.Ignore != nil && e.Ignore.Ignored(sub.Ignore, o) {
			continue
		}
		if e.isSeen(ctx, sub.ID, o.DedupKey) {
			continue
		}
		batch[o.DedupKey] = true
		fresh = append(fresh, o)
	}

	if len(fresh) == 0 && res.Omitted == 0 {
		if err := e.Subs.RecordSuccess(ctx, sub.ID); err != nil && !errors.Is(err, subs.ErrNotFound) {
			log.Error("record success", "err", err)
		}
		return true
	}

	limit := e.MaxPostsPerPoll
	if limit <= 0 {
		limit = DefaultMaxPostsPerPoll
	}
	head, rest := fresh, []model.Observation(nil)
	if len(fresh) > limit {
		head, rest = fresh[:limit], fresh[limit:]
	}
	head, detailErr := e.details(ctx, src, head)
	if detailErr != nil {
		st.GroupErrors++
		log.Warn("some details couldn't be fetched; will retry next poll", "err", detailErr)
	}
	msgs := make([]sink.Message, 0, len(head)+1)
	for _, o := range head {
		msgs = append(msgs, src.Format(o))
	}
	hasSummary := len(rest) > 0 || res.Omitted > 0
	if hasSummary {
		names := make([]string, 0, len(rest))
		for _, o := range rest {
			names = append(names, displayName(o))
		}
		msgs = append(msgs, src.Summary(names, len(rest)+res.Omitted))
	}

	if len(msgs) == 0 {
		return false
	}

	results := e.Sink.Post(ctx, sink.Target{GuildID: sub.GuildID, ChannelID: sub.ChannelID}, msgs)
	var permErr, retryErr error
	for i, r := range results {
		isSummary := hasSummary && i == len(msgs)-1
		var keys []string
		if isSummary {
			for _, o := range rest {
				keys = append(keys, o.DedupKey)
			}
		} else if i < len(head) {
			keys = []string{head[i].DedupKey}
		}
		switch r.Outcome {
		case sink.OK:
			for _, k := range keys {
				e.markSeen(ctx, sub.ID, k)
			}
			if !isSummary {
				st.Posted++
			}
		case sink.PermanentMessage:
			log.Warn("message rejected; dropping it", "title", msgs[i].Title, "err", r.Err)
			for _, k := range keys {
				e.markSeen(ctx, sub.ID, k)
			}
			st.Dropped++
		case sink.PermanentSubscription:
			if permErr == nil {
				permErr = r.Err
			}
		case sink.Retryable:
			if retryErr == nil {
				retryErr = r.Err
			}
		case sink.Skipped:
		}
	}

	if permErr != nil {
		reason := "send failed: " + permErr.Error()
		if _, err := e.Subs.Pause(ctx, sub.ID, reason); err != nil && !errors.Is(err, subs.ErrNotFound) {
			log.Error("pause subscription", "err", err)
		}
		st.Paused++
		log.Warn("paused subscription after a permanent send error", "err", permErr)
		return true
	}
	if retryErr != nil {
		st.Failed++
		paused, err := e.Subs.RecordFailure(ctx, sub.ID, retryErr, e.FailurePauseAfter)
		if err != nil && !errors.Is(err, subs.ErrNotFound) {
			log.Error("record failure", "err", err)
		}
		if paused {
			st.Paused++
			log.Warn("paused subscription after continuous send failures", "err", retryErr)
			return true
		}
		log.Warn("send failed; will retry next poll", "err", retryErr)
		return false
	}
	if err := e.Subs.RecordSuccess(ctx, sub.ID); err != nil && !errors.Is(err, subs.ErrNotFound) {
		log.Error("record success", "err", err)
	}
	return detailErr == nil
}

// maxDetailErrors stops a struggling API from holding up the poll, while one bad item
// doesn't hold up the rest.
const maxDetailErrors = 3

// details completes observations for sources that fetch details separately. Any that fail
// are left out, so they stay unseen and are retried at the next poll.
func (e *Engine) details(ctx context.Context, src source.Source, in []model.Observation) ([]model.Observation, error) {
	d, ok := src.(source.Detailer)
	if !ok {
		return in, nil
	}
	var errs []error
	out := make([]model.Observation, 0, len(in))
	for _, o := range in {
		full, err := d.Detail(ctx, o)
		if err != nil {
			errs = append(errs, err)
			if len(errs) == maxDetailErrors || ctx.Err() != nil {
				break
			}
			continue
		}
		out = append(out, full)
	}
	return out, errors.Join(errs...)
}

func displayName(o model.Observation) string {
	if o.CommonName != "" {
		return o.CommonName
	}
	if o.Location.Name != "" {
		return o.Location.Name
	}
	return o.ID
}

// Baseline immediately baselines one subscription (used after /subscribe and /admin allow,
// so the first real poll isn't up to an hour away). It's a no-op if the subscription is
// already baselined, paused or gone. On error the poll loop will baseline it later.
func (e *Engine) Baseline(ctx context.Context, subID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	sub, err := e.Subs.Get(ctx, subID)
	if errors.Is(err, subs.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if sub.Status != model.StatusActive || sub.BaselinedAt != nil {
		return nil
	}
	src, ok := e.Sources.Get(sub.SourceType)
	if !ok {
		return fmt.Errorf("unknown source type %q", sub.SourceType)
	}
	var st Stats
	gk := sub.GroupKey()
	var from int64
	if cursored, ok := src.(source.Cursored); ok {
		rec, err := store.GetJSON[cursorRecord](ctx, e.Store, cursorKey(gk))
		if errors.Is(err, store.ErrNotFound) {
			max, err := cursored.InitCursor(ctx, sub.Query)
			if err != nil {
				return err
			}
			if err := store.PutJSON(ctx, e.Store, cursorKey(gk), cursorRecord{Fetch: max, Pending: max}, 0); err != nil {
				return err
			}
			e.markBaselined(ctx, sub, &st)
			return nil
		}
		if err != nil {
			return err
		}
		from = rec.Fetch
	}
	res, err := src.Fetch(ctx, sub.Query, from)
	if err != nil {
		return err
	}
	for _, o := range res.Observations {
		e.markSeen(ctx, sub.ID, o.DedupKey)
	}
	e.markBaselined(ctx, sub, &st)
	return nil
}

// SeedPreviewCursors sets missing cursors for previewable sources to roughly a day back.
// Only for dry runs: it makes the next poll show recent results instead of starting from now.
func (e *Engine) SeedPreviewCursors(ctx context.Context) error {
	all, err := e.Subs.List(ctx)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, sub := range all {
		gk := sub.GroupKey()
		if done[gk] || sub.Status != model.StatusActive {
			continue
		}
		done[gk] = true
		src, ok := e.Sources.Get(sub.SourceType)
		if !ok {
			continue
		}
		p, ok := src.(source.Previewer)
		if !ok {
			continue
		}
		if ok, err := store.Exists(ctx, e.Store, cursorKey(gk)); err != nil || ok {
			continue
		}
		c, err := p.PreviewCursor(ctx, sub.Query)
		if err != nil {
			return fmt.Errorf("preview cursor for %s: %w", gk, err)
		}
		if err := store.PutJSON(ctx, e.Store, cursorKey(gk), cursorRecord{Fetch: c, Pending: c}, 0); err != nil {
			return err
		}
	}
	return nil
}

// Run polls until ctx is cancelled. Source types are polled on their own interval
// (perType overrides def). Each interval group polls once immediately at start.
func (e *Engine) Run(ctx context.Context, def time.Duration, perType map[string]time.Duration) {
	byInterval := map[time.Duration][]string{}
	for t := range e.Sources {
		iv := def
		if v, ok := perType[t]; ok && v > 0 {
			iv = v
		}
		byInterval[iv] = append(byInterval[iv], t)
	}
	var wg sync.WaitGroup
	for iv, types := range byInterval {
		sort.Strings(types)
		wg.Add(1)
		go func(iv time.Duration, types []string) {
			defer wg.Done()
			t := time.NewTicker(iv)
			defer t.Stop()
			for {
				if _, err := e.PollOnce(ctx, types...); err != nil && ctx.Err() == nil {
					e.Log.Error("poll failed", "types", types, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}(iv, types)
	}
	wg.Wait()
}

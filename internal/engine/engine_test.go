package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

// --- fakes ---

type fakeSource struct {
	typ     string
	mu      sync.Mutex
	obs     map[string][]model.Observation // by query key
	errs    map[string]error
	omitted int
	fetches int
}

func newFakeSource(typ string) *fakeSource {
	return &fakeSource{typ: typ, obs: map[string][]model.Observation{}, errs: map[string]error{}}
}

func (f *fakeSource) Type() string { return f.typ }

func (f *fakeSource) set(q model.Query, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []model.Observation
	for _, n := range names {
		out = append(out, obs(n))
	}
	f.obs[q.Key()] = out
}

func (f *fakeSource) Fetch(_ context.Context, q model.Query, _ int64) (source.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetches++
	if err := f.errs[q.Key()]; err != nil {
		return source.Result{}, err
	}
	return source.Result{Observations: append([]model.Observation(nil), f.obs[q.Key()]...), Omitted: f.omitted}, nil
}

func (f *fakeSource) Format(o model.Observation) sink.Message {
	return sink.Message{Title: o.CommonName}
}

func (f *fakeSource) Summary(names []string, more int) sink.Message {
	return sink.Message{Title: fmt.Sprintf("…and %d more", more)}
}

func obs(name string) model.Observation {
	return model.Observation{Source: "fake", ID: name, CommonName: name, DedupKey: name}
}

// cursorSource behaves like iNat: items have increasing IDs and can become
// verifiable (visible) after they're created.
type cursorSource struct {
	fakeSource
	items   []cursorItem
	maxID   int64
	lastArg int64
}

type cursorItem struct {
	id      int64
	visible bool
}

func (c *cursorSource) InitCursor(context.Context, model.Query) (int64, error) { return c.maxID, nil }

func (c *cursorSource) add(id int64, visible bool) {
	c.items = append(c.items, cursorItem{id, visible})
	if id > c.maxID {
		c.maxID = id
	}
}

func (c *cursorSource) Fetch(_ context.Context, _ model.Query, cursor int64) (source.Result, error) {
	c.lastArg = cursor
	var res source.Result
	for _, it := range c.items {
		if it.id <= cursor {
			continue
		}
		if it.id > res.MaxCursor {
			res.MaxCursor = it.id
		}
		if it.visible {
			n := strconv.FormatInt(it.id, 10)
			res.Observations = append(res.Observations, model.Observation{ID: n, CommonName: "obs " + n, DedupKey: n})
		}
	}
	return res, nil
}

type fakeSink struct {
	mu   sync.Mutex
	sent map[string][]string // channel → titles
	// outcome returns the outcome for a message; nil means OK.
	outcome func(t sink.Target, m sink.Message) sink.Outcome
	onPost  func()
}

func newFakeSink() *fakeSink { return &fakeSink{sent: map[string][]string{}} }

func (f *fakeSink) Post(_ context.Context, t sink.Target, msgs []sink.Message) []sink.Result {
	if f.onPost != nil {
		f.onPost()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	res := make([]sink.Result, len(msgs))
	stopped := false
	for i, m := range msgs {
		if stopped {
			res[i] = sink.Result{Outcome: sink.Skipped}
			continue
		}
		o := sink.OK
		if f.outcome != nil {
			o = f.outcome(t, m)
		}
		res[i] = sink.Result{Outcome: o}
		if o != sink.OK {
			res[i].Err = errors.New(o.String())
		}
		if o == sink.OK {
			f.sent[t.ChannelID] = append(f.sent[t.ChannelID], m.Title)
		}
		if o == sink.PermanentSubscription {
			stopped = true
		}
	}
	return res
}

func (f *fakeSink) take(ch string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent[ch]
	delete(f.sent, ch)
	return out
}

type nameIgnorer map[string]bool

func (n nameIgnorer) Ignored(_ model.IgnoreSettings, o model.Observation) bool {
	return n[o.CommonName]
}

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { return c.t }

type harness struct {
	t     *testing.T
	ctx   context.Context
	clk   *clock
	store *memory.Store
	subs  *subs.Service
	src   *fakeSource
	sink  *fakeSink
	eng   *Engine
	beats int
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, ctx: context.Background(), clk: &clock{time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}}
	h.store = memory.New()
	h.store.Now = h.clk.Now
	h.subs = subs.New(h.store)
	h.subs.Now = h.clk.Now
	h.src = newFakeSource("fake")
	h.sink = newFakeSink()
	h.eng = New(h.subs, h.store, source.Registry{"fake": h.src}, h.sink, nameIgnorer{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.eng.Now = h.clk.Now
	h.eng.Heartbeat = func(context.Context) error { h.beats++; return nil }
	return h
}

func (h *harness) allow(guild string) {
	h.t.Helper()
	if _, _, err := h.subs.AllowGuild(h.ctx, guild, "test", 0); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) subscribe(guild, channel string, q model.Query) *model.Subscription {
	h.t.Helper()
	return h.subscribeType("fake", guild, channel, q)
}

func (h *harness) subscribeType(typ, guild, channel string, q model.Query) *model.Subscription {
	h.t.Helper()
	res, err := h.subs.Upsert(h.ctx, subs.UpsertRequest{GuildID: guild, ChannelID: channel, SourceType: typ, Query: q})
	if err != nil {
		h.t.Fatal(err)
	}
	return res.Sub
}

func (h *harness) poll() Stats {
	h.t.Helper()
	st, err := h.eng.PollOnce(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return st
}

func (h *harness) get(id string) *model.Subscription {
	h.t.Helper()
	s, err := h.subs.Get(h.ctx, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

var qIL = model.Query{Region: "US-IL"}

// --- tests ---

func TestFirstPollBaselinesAndPostsNothing(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.src.set(qIL, "A", "B")

	st := h.poll()
	eq(t, h.sink.take("c"), nil)
	if st.Baselined != 1 || h.get(sub.ID).BaselinedAt == nil {
		t.Fatalf("expected baseline, stats %+v", st)
	}

	h.src.set(qIL, "A", "B", "C")
	h.poll()
	eq(t, h.sink.take("c"), []string{"C"})

	h.poll()
	eq(t, h.sink.take("c"), nil)
}

func TestIgnoreAndInBatchDedup(t *testing.T) {
	h := newHarness(t)
	h.eng.Ignore = nameIgnorer{"Common": true}
	h.allow("g")
	h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "Common", "Rare", "Rare")
	h.poll()
	eq(t, h.sink.take("c"), []string{"Rare"})
}

func TestNonAllowlistedGuildSkipped(t *testing.T) {
	h := newHarness(t)
	h.subscribe("g", "c", qIL)
	h.src.set(qIL, "A")
	st := h.poll()
	if st.Groups != 0 || h.src.fetches != 0 {
		t.Fatalf("non-allowlisted guild should be skipped: %+v", st)
	}
}

func TestAllowRebaselines(t *testing.T) {
	h := newHarness(t)
	sub := h.subscribe("g", "c", qIL) // imported before the guild is allowed
	h.src.set(qIL, "Backlog1", "Backlog2")
	h.poll()
	h.allow("g")
	h.poll()
	eq(t, h.sink.take("c"), nil)
	if h.get(sub.ID).BaselinedAt == nil {
		t.Fatal("should be baselined")
	}
	h.src.set(qIL, "Backlog1", "Backlog2", "New")
	h.poll()
	eq(t, h.sink.take("c"), []string{"New"})
}

func TestRevokeThenAllowRebaselines(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	h.subscribe("g", "c", qIL)
	h.poll()
	if err := h.subs.RevokeGuild(h.ctx, "g"); err != nil {
		t.Fatal(err)
	}
	h.src.set(qIL, "WhileRevoked")
	h.poll()
	h.allow("g")
	h.poll()
	eq(t, h.sink.take("c"), nil)
}

func TestUnpauseAndReinviteRebaseline(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()

	// Pause, backlog accumulates, re-subscribe (un-pause) → no backlog.
	if _, err := h.subs.Pause(h.ctx, sub.ID, model.PauseByUser); err != nil {
		t.Fatal(err)
	}
	h.src.set(qIL, "WhilePaused")
	h.poll()
	res, err := h.subs.Upsert(h.ctx, subs.UpsertRequest{GuildID: "g", ChannelID: "c", SourceType: "fake", Query: qIL})
	if err != nil || !res.Resumed || res.Created {
		t.Fatalf("expected resume, got %+v %v", res, err)
	}
	h.poll()
	eq(t, h.sink.take("c"), nil)

	// Kicked, then re-invited → no backlog.
	if _, err := h.subs.PauseGuild(h.ctx, "g", model.PauseRemoved); err != nil {
		t.Fatal(err)
	}
	h.src.set(qIL, "WhilePaused", "WhileRemoved")
	h.poll()
	if _, err := h.subs.ResumeGuild(h.ctx, "g", model.PauseRemoved); err != nil {
		t.Fatal(err)
	}
	h.poll()
	eq(t, h.sink.take("c"), nil)
	h.src.set(qIL, "WhilePaused", "WhileRemoved", "Fresh")
	h.poll()
	eq(t, h.sink.take("c"), []string{"Fresh"})
}

func TestCapAndSummary(t *testing.T) {
	h := newHarness(t)
	h.eng.MaxPostsPerPoll = 2
	h.allow("g")
	h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A", "B", "C", "D")
	h.poll()
	eq(t, h.sink.take("c"), []string{"A", "B", "…and 2 more"})
	h.poll()
	eq(t, h.sink.take("c"), nil) // summarised items are seen
}

func TestSummaryFailureLeavesOverflowUnseen(t *testing.T) {
	h := newHarness(t)
	h.eng.MaxPostsPerPoll = 1
	h.allow("g")
	h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A", "B")
	h.sink.outcome = func(_ sink.Target, m sink.Message) sink.Outcome {
		if m.Title == "…and 1 more" {
			return sink.Retryable
		}
		return sink.OK
	}
	h.poll()
	eq(t, h.sink.take("c"), []string{"A"})
	h.sink.outcome = nil
	h.poll()
	eq(t, h.sink.take("c"), []string{"B"})
}

func TestOmittedCountsInSummary(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A")
	h.src.omitted = 7
	h.poll()
	eq(t, h.sink.take("c"), []string{"A", "…and 7 more"})
}

func TestSeenOnlyAfterSuccessfulSend(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A", "B")
	h.sink.outcome = func(_ sink.Target, m sink.Message) sink.Outcome {
		if m.Title == "B" {
			return sink.Retryable
		}
		return sink.OK
	}
	h.poll()
	eq(t, h.sink.take("c"), []string{"A"})
	if s := h.get(sub.ID); s.ConsecutiveFailures != 1 || s.Status != model.StatusActive {
		t.Fatalf("expected 1 failure, active: %+v", s)
	}
	h.sink.outcome = nil
	h.poll()
	eq(t, h.sink.take("c"), []string{"B"})
	if s := h.get(sub.ID); s.ConsecutiveFailures != 0 || s.LastSuccessAt == nil {
		t.Fatalf("expected reset: %+v", s)
	}
}

func TestBadMessageDroppedOthersContinue(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	beats := h.beats
	h.src.set(qIL, "Bad", "Good")
	h.sink.outcome = func(_ sink.Target, m sink.Message) sink.Outcome {
		if m.Title == "Bad" {
			return sink.PermanentMessage
		}
		return sink.OK
	}
	st := h.poll()
	eq(t, h.sink.take("c"), []string{"Good"})
	if st.Dropped != 1 || h.beats != beats+1 {
		t.Fatalf("stats %+v beats %d", st, h.beats)
	}
	if s := h.get(sub.ID); s.Status != model.StatusActive || s.ConsecutiveFailures != 0 {
		t.Fatalf("400 must not count as failure: %+v", s)
	}
	h.sink.outcome = nil
	h.poll()
	eq(t, h.sink.take("c"), nil) // dropped message was marked seen
}

func TestPermanentErrorPauses(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	other := h.subscribe("g", "c2", qIL)
	h.poll()
	h.src.set(qIL, "A")
	h.sink.outcome = func(tg sink.Target, _ sink.Message) sink.Outcome {
		if tg.ChannelID == "c" {
			return sink.PermanentSubscription
		}
		return sink.OK
	}
	h.poll()
	if s := h.get(sub.ID); s.Status != model.StatusPaused || s.PauseReason == "" {
		t.Fatalf("expected paused: %+v", s)
	}
	if s := h.get(other.ID); s.Status != model.StatusActive {
		t.Fatalf("other sub unaffected: %+v", s)
	}
	eq(t, h.sink.take("c2"), []string{"A"})
}

func TestContinuousFailuresPauseAfter24h(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A")
	h.sink.outcome = func(sink.Target, sink.Message) sink.Outcome { return sink.Retryable }
	for i := 0; i < 24; i++ {
		h.poll()
		if s := h.get(sub.ID); s.Status != model.StatusActive {
			t.Fatalf("paused too early at hour %d", i)
		}
		h.clk.t = h.clk.t.Add(time.Hour)
	}
	h.poll()
	if s := h.get(sub.ID); s.Status != model.StatusPaused || s.PauseReason != model.PauseSendFailures {
		t.Fatalf("expected send-failures pause: %+v", s)
	}
}

func TestFailingGroupDoesNotBlockOthers(t *testing.T) {
	h := newHarness(t)
	qMO := model.Query{Region: "US-MO"}
	h.allow("g")
	h.subscribe("g", "il", qIL)
	h.subscribe("g", "mo", qMO)
	h.poll()
	h.src.set(qIL, "IL1")
	h.src.set(qMO, "MO1")
	h.src.errs[qIL.Key()] = errors.New("eBird down")
	st := h.poll()
	if st.GroupErrors != 1 {
		t.Fatalf("stats %+v", st)
	}
	eq(t, h.sink.take("mo"), []string{"MO1"})
	eq(t, h.sink.take("il"), nil)
	delete(h.src.errs, qIL.Key())
	h.poll()
	eq(t, h.sink.take("il"), []string{"IL1"})
}

type detailSource struct {
	*fakeSource
	bad   map[string]bool
	calls int
}

func (d *detailSource) Detail(_ context.Context, o model.Observation) (model.Observation, error) {
	d.calls++
	if d.bad[o.CommonName] {
		return o, errors.New("429")
	}
	o.CommonName += "+"
	return o, nil
}

func TestDetailsOnlyForPosts(t *testing.T) {
	h := newHarness(t)
	d := &detailSource{fakeSource: h.src, bad: map[string]bool{"B": true}}
	h.eng.Sources = source.Registry{"fake": d}
	h.allow("g")
	h.src.set(qIL, "old1", "old2")
	h.subscribe("g", "c", qIL)
	h.poll()
	if d.calls != 0 {
		t.Fatalf("baselining fetched %d details", d.calls)
	}
	h.src.set(qIL, "old1", "old2", "A", "B", "C")
	if st := h.poll(); st.GroupErrors != 1 {
		t.Fatalf("stats %+v", st)
	}
	eq(t, h.sink.take("c"), []string{"A+", "C+"})
	if d.calls != 3 {
		t.Fatalf("calls = %d, want 3 (new ones only)", d.calls)
	}
	// The failed one is retried.
	d.bad = nil
	h.poll()
	eq(t, h.sink.take("c"), []string{"B+"})
}

type bulkSource struct{ *fakeSource }

func (bulkSource) Bulk() bool { return true }

func TestBulkSourcesPollLast(t *testing.T) {
	h := newHarness(t)
	// "a-bulk" sorts before "fake", so only Bulk can put it last.
	b := bulkSource{newFakeSource("a-bulk")}
	h.eng.Sources = source.Registry{"fake": h.src, "a-bulk": b}
	h.allow("g")
	h.subscribeType("a-bulk", "g", "c", qIL)
	h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "rare")
	b.set(qIL, "checklist")
	h.poll()
	eq(t, h.sink.take("c"), []string{"rare", "checklist"})
}

func TestSharedFetchPerQuery(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	h.allow("g2")
	h.subscribe("g", "c1", qIL)
	h.subscribe("g2", "c2", qIL)
	h.poll()
	if h.src.fetches != 1 {
		t.Fatalf("expected one shared fetch, got %d", h.src.fetches)
	}
}

func TestHeartbeatEveryLoop(t *testing.T) {
	h := newHarness(t)
	h.poll()
	h.poll()
	if h.beats != 2 {
		t.Fatalf("beats = %d", h.beats)
	}
}

func TestConcurrentUnsubscribeDoesNotResurrect(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A")
	h.sink.onPost = func() {
		// /unsubscribe lands while the engine is mid-send.
		if err := h.subs.Delete(h.ctx, sub.ID); err != nil {
			t.Error(err)
		}
	}
	h.poll()
	if _, err := h.subs.Get(h.ctx, sub.ID); !errors.Is(err, subs.ErrNotFound) {
		t.Fatalf("subscription resurrected: %v", err)
	}
}

func TestDeletedBeforeProcessingIsSkipped(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A")
	if err := h.subs.Delete(h.ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	h.poll()
	eq(t, h.sink.take("c"), nil)
}

func TestImmediateBaseline(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.src.set(qIL, "Old")
	if err := h.eng.Baseline(h.ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	if h.get(sub.ID).BaselinedAt == nil {
		t.Fatal("not baselined")
	}
	h.src.set(qIL, "Old", "New")
	h.poll()
	eq(t, h.sink.take("c"), []string{"New"})
}

func TestPurgeRemovedAfter30Days(t *testing.T) {
	h := newHarness(t)
	h.allow("g")
	sub := h.subscribe("g", "c", qIL)
	h.poll()
	h.src.set(qIL, "A")
	h.subs.PauseGuild(h.ctx, "g", model.PauseRemoved)
	h.clk.t = h.clk.t.Add(29 * 24 * time.Hour)
	h.poll()
	if _, err := h.subs.Get(h.ctx, sub.ID); err != nil {
		t.Fatal("purged too early")
	}
	h.clk.t = h.clk.t.Add(2 * 24 * time.Hour)
	h.poll()
	if _, err := h.subs.Get(h.ctx, sub.ID); !errors.Is(err, subs.ErrNotFound) {
		t.Fatal("expected purge")
	}
}

// --- cursor sources ---

func newCursorHarness(t *testing.T) (*harness, *cursorSource) {
	h := newHarness(t)
	cs := &cursorSource{fakeSource: *newFakeSource("cur")}
	h.eng.Sources = source.Registry{"cur": cs}
	return h, cs
}

func TestCursorInitStartsFromNow(t *testing.T) {
	h, cs := newCursorHarness(t)
	cs.add(100, true)
	h.allow("g")
	sub := h.subscribeType("cur", "g", "c", qIL)
	h.poll()
	if h.get(sub.ID).BaselinedAt == nil {
		t.Fatal("not baselined")
	}
	eq(t, h.sink.take("c"), nil)
	cs.add(101, true)
	h.poll()
	eq(t, h.sink.take("c"), []string{"obs 101"})
	h.poll()
	eq(t, h.sink.take("c"), nil)
}

func TestCursorTrailsByOnePollAndCatchesLateVerifiable(t *testing.T) {
	h, cs := newCursorHarness(t)
	cs.add(100, true)
	h.allow("g")
	h.subscribeType("cur", "g", "c", qIL)
	h.poll() // init cursor at 100

	cs.add(101, false) // created, not yet verifiable (photo still uploading)
	cs.add(102, true)
	h.poll()
	eq(t, h.sink.take("c"), []string{"obs 102"})
	if cs.lastArg != 100 {
		t.Fatalf("fetched above %d", cs.lastArg)
	}

	cs.items[1].visible = true // 101 becomes verifiable an hour later
	h.poll()
	if cs.lastArg != 100 {
		t.Fatalf("cursor should trail by one poll; fetched above %d", cs.lastArg)
	}
	eq(t, h.sink.take("c"), []string{"obs 101"}) // 102 already seen

	h.poll()
	if cs.lastArg != 102 {
		t.Fatalf("expected cursor 102, got %d", cs.lastArg)
	}
}

func TestCursorHeldWhileSubscriptionFailing(t *testing.T) {
	h, cs := newCursorHarness(t)
	cs.add(10, true)
	h.allow("g")
	h.subscribeType("cur", "g", "ok", qIL)
	h.subscribeType("cur", "g", "bad", qIL)
	h.poll()
	cs.add(11, true)
	h.sink.outcome = func(tg sink.Target, _ sink.Message) sink.Outcome {
		if tg.ChannelID == "bad" {
			return sink.Retryable
		}
		return sink.OK
	}
	for i := 0; i < 3; i++ {
		h.poll()
		h.clk.t = h.clk.t.Add(time.Hour)
	}
	if cs.lastArg != 10 {
		t.Fatalf("cursor advanced while failing: %d", cs.lastArg)
	}
	eq(t, h.sink.take("ok"), []string{"obs 11"}) // only once, thanks to seen keys
	h.sink.outcome = nil
	h.poll()
	eq(t, h.sink.take("bad"), []string{"obs 11"})
	h.poll()
	h.poll()
	if cs.lastArg != 11 {
		t.Fatalf("cursor should advance after recovery, got %d", cs.lastArg)
	}
}

func TestCursorBaselineOfSecondSubscriptionKeepsCursor(t *testing.T) {
	h, cs := newCursorHarness(t)
	cs.add(10, true)
	h.allow("g")
	h.subscribeType("cur", "g", "a", qIL)
	h.poll()
	cs.add(11, true)
	h.poll()
	eq(t, h.sink.take("a"), []string{"obs 11"})
	before, _ := store.GetJSON[cursorRecord](h.ctx, h.store, cursorKey(model.GroupKey("cur", qIL)))

	b := h.subscribeType("cur", "g", "b", qIL)
	if err := h.eng.Baseline(h.ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	after, _ := store.GetJSON[cursorRecord](h.ctx, h.store, cursorKey(model.GroupKey("cur", qIL)))
	if before != after {
		t.Fatalf("baseline of a second sub must not reset the shared cursor: %+v → %+v", before, after)
	}
	h.poll()
	eq(t, h.sink.take("b"), nil)
}

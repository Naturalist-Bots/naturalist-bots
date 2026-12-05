package subs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
)

func newSvc(t *testing.T) (*Service, *memory.Store) {
	st := memory.New()
	return New(st), st
}

var ctx = context.Background()

func req(guild, ch, region string) UpsertRequest {
	return UpsertRequest{GuildID: guild, ChannelID: ch, SourceType: model.SourceEBirdNotable,
		Query: model.Query{Region: region}, Ignore: model.IgnoreSettings{List: "us-il"}, EnforceCap: true}
}

func TestUpsertByIdentity(t *testing.T) {
	s, _ := newSvc(t)
	r1, err := s.Upsert(ctx, req("g", "c", "US-IL"))
	if err != nil || !r1.Created {
		t.Fatalf("%+v %v", r1, err)
	}
	r2 := req("g", "c", "US-IL")
	r2.Ignore = model.IgnoreSettings{List: "none"}
	res, err := s.Upsert(ctx, r2)
	if err != nil || res.Created || !res.Modified || res.Sub.ID != r1.Sub.ID {
		t.Fatalf("expected update of same sub: %+v %v", res, err)
	}
	all, _ := s.List(ctx)
	if len(all) != 1 || all[0].Ignore.List != "none" {
		t.Fatalf("got %+v", all)
	}
	// Different channel → different identity.
	r3, _ := s.Upsert(ctx, req("g", "c2", "US-IL"))
	if !r3.Created {
		t.Fatal("different channel should create")
	}
	if len(r1.Sub.ID) != 36 {
		t.Fatalf("IDs should be full UUIDs: %s", r1.Sub.ID)
	}
}

func TestCap(t *testing.T) {
	s, _ := newSvc(t)
	s.GuildCap = 2
	s.Upsert(ctx, req("g", "c1", "US-IL"))
	s.Upsert(ctx, req("g", "c2", "US-IL"))
	if _, err := s.Upsert(ctx, req("g", "c3", "US-IL")); !errors.Is(err, ErrCapReached) {
		t.Fatalf("want cap error, got %v", err)
	}
	// Updating an existing one is fine at the cap.
	if _, err := s.Upsert(ctx, req("g", "c1", "US-IL")); err != nil {
		t.Fatal(err)
	}
	// Per-guild override.
	s.AllowGuild(ctx, "g", "admin", 3)
	if _, err := s.Upsert(ctx, req("g", "c3", "US-IL")); err != nil {
		t.Fatal(err)
	}
	// Other guilds unaffected.
	if _, err := s.Upsert(ctx, req("other", "x", "US-IL")); err != nil {
		t.Fatal(err)
	}
}

func TestCapIsAtomic(t *testing.T) {
	s, _ := newSvc(t)
	s.GuildCap = 5
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.Upsert(ctx, req("g", string(rune('a'+i)), "US-IL"))
		}(i)
	}
	wg.Wait()
	all, _ := s.ListGuild(ctx, "g")
	if len(all) != 5 {
		t.Fatalf("cap exceeded under concurrency: %d", len(all))
	}
}

func TestGetInGuild(t *testing.T) {
	s, _ := newSvc(t)
	r, _ := s.Upsert(ctx, req("g", "c", "US-IL"))
	if _, err := s.GetInGuild(ctx, "other", r.Sub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-guild access must fail: %v", err)
	}
	if _, err := s.GetInGuild(ctx, "g", r.Sub.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteRemovesSeenKeys(t *testing.T) {
	s, st := newSvc(t)
	r, _ := s.Upsert(ctx, req("g", "c", "US-IL"))
	st.Put(ctx, store.SeenKey(r.Sub.ID, "x"), []byte("1"), time.Hour)
	if err := s.Delete(ctx, r.Sub.ID); err != nil {
		t.Fatal(err)
	}
	kvs, _ := st.List(ctx, store.PrefixSeen)
	if len(kvs) != 0 {
		t.Fatalf("seen keys left: %v", kvs)
	}
	if _, err := s.Modify(ctx, r.Sub.ID, func(*model.Subscription) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatal("modify after delete must not resurrect")
	}
	if _, err := s.Get(ctx, r.Sub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("resurrected")
	}
}

func TestReconcileAndResume(t *testing.T) {
	s, _ := newSvc(t)
	a, _ := s.Upsert(ctx, req("present", "c", "US-IL"))
	b, _ := s.Upsert(ctx, req("gone", "c-gone", "US-IL"))
	s.MarkBaselined(ctx, b.Sub.ID, time.Now())
	paused, err := s.ReconcileGuilds(ctx, map[string]bool{"present": true})
	if err != nil || len(paused) != 1 || paused[0] != "gone" {
		t.Fatalf("%v %v", paused, err)
	}
	if x, _ := s.Get(ctx, a.Sub.ID); x.Status != model.StatusActive {
		t.Fatal("present guild paused")
	}
	if x, _ := s.Get(ctx, b.Sub.ID); x.Status != model.StatusPaused || x.PauseReason != model.PauseRemoved {
		t.Fatalf("%+v", x)
	}
	ids, _ := s.ResumeGuild(ctx, "gone", model.PauseRemoved)
	if len(ids) != 1 {
		t.Fatal("not resumed")
	}
	if x, _ := s.Get(ctx, b.Sub.ID); x.Status != model.StatusActive || x.BaselinedAt != nil {
		t.Fatalf("resume must clear baseline: %+v", x)
	}
}

func TestResumeGuildOnlyMatchingReason(t *testing.T) {
	s, _ := newSvc(t)
	r, _ := s.Upsert(ctx, req("g", "c", "US-IL"))
	s.Pause(ctx, r.Sub.ID, model.PauseSendFailures)
	ids, _ := s.ResumeGuild(ctx, "g", model.PauseRemoved)
	if len(ids) != 0 {
		t.Fatal("must only resume subs paused as removed")
	}
}

func TestAllowGuildReturnsRebaseline(t *testing.T) {
	s, _ := newSvc(t)
	r, _ := s.Upsert(ctx, req("g", "c", "US-IL"))
	s.MarkBaselined(ctx, r.Sub.ID, time.Now())
	newly, ids, err := s.AllowGuild(ctx, "g", "admin", 0)
	if err != nil || !newly || len(ids) != 1 {
		t.Fatalf("%v %v %v", newly, ids, err)
	}
	if x, _ := s.Get(ctx, r.Sub.ID); x.BaselinedAt != nil {
		t.Fatal("allow must clear baseline")
	}
	s.MarkBaselined(ctx, r.Sub.ID, time.Now())
	newly, ids, _ = s.AllowGuild(ctx, "g", "admin", 5)
	if newly || len(ids) != 0 {
		t.Fatal("re-allowing an allowed guild must not rebaseline")
	}
	g, _ := s.GetGuild(ctx, "g")
	if g.SubscriptionCap != 5 {
		t.Fatalf("cap override not saved: %+v", g)
	}
}

func TestImportSubscription(t *testing.T) {
	s, st := newSvc(t)
	in := model.Subscription{GuildID: "g", ChannelID: "c", SourceType: model.SourceEBirdNotable,
		Query: model.Query{Region: "US-IL"}, Ignore: model.IgnoreSettings{List: "us-il"}}
	created, _, err := s.ImportSubscription(ctx, in)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	all, _ := s.List(ctx)
	id := all[0].ID
	if all[0].BaselinedAt != nil || all[0].Status != model.StatusActive {
		t.Fatalf("imported sub must start un-baselined and active: %+v", all[0])
	}
	s.MarkBaselined(ctx, id, time.Now())
	st.Put(ctx, store.SeenKey(id, "k"), []byte("1"), time.Hour)

	in.Ignore.Extra = []string{"Snow Goose"}
	created, changed, err := s.ImportSubscription(ctx, in)
	if err != nil || created || !changed {
		t.Fatal(created, changed, err)
	}
	x, _ := s.Get(ctx, id)
	if x.BaselinedAt == nil || len(x.Ignore.Extra) != 1 {
		t.Fatalf("re-import must keep baseline and update options: %+v", x)
	}
	if ok, _ := store.Exists(ctx, st, store.SeenKey(id, "k")); !ok {
		t.Fatal("re-import must keep seen keys")
	}
	_, changed, _ = s.ImportSubscription(ctx, in)
	if changed {
		t.Fatal("identical re-import should be unchanged")
	}
}

func TestRecordFailurePausesAfter(t *testing.T) {
	s, _ := newSvc(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	r, _ := s.Upsert(ctx, req("g", "c", "US-IL"))
	p, _ := s.RecordFailure(ctx, r.Sub.ID, errors.New("x"), 24*time.Hour)
	if p {
		t.Fatal("paused too early")
	}
	now = now.Add(25 * time.Hour)
	p, _ = s.RecordFailure(ctx, r.Sub.ID, errors.New("x"), 24*time.Hour)
	if !p {
		t.Fatal("should pause")
	}
	s.RecordSuccess(ctx, r.Sub.ID)
	x, _ := s.Get(ctx, r.Sub.ID)
	if x.ConsecutiveFailures != 0 || x.FirstFailureAt != nil {
		t.Fatalf("%+v", x)
	}
}

package portable

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

const seed = `
subscriptions:
  - guild: "1"
    channel: "10"
    source: ebird-notable
    query: {region: US-IL}
    ignore: {list: us-il}
  - guild: "2"
    channel: "20"
    source: ebird-notable
    query: {region: US-MO}
    ignore: {list: us-mo, extraIgnore: [Snow Goose]}
`

func mustRead(t *testing.T, s string) File {
	t.Helper()
	f, err := Read(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestImportUpsertKeepsState(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	svc := subs.New(st)
	f := mustRead(t, seed)

	d, err := Plan(ctx, svc, f, false)
	if err != nil || len(d.Changes) != 2 {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := Apply(ctx, svc, f, false, "test"); err != nil {
		t.Fatal(err)
	}
	all, _ := svc.List(ctx)
	if len(all) != 2 {
		t.Fatalf("got %d", len(all))
	}
	for _, s := range all {
		if s.BaselinedAt != nil {
			t.Fatal("imported subs must be un-baselined")
		}
		svc.MarkBaselined(ctx, s.ID, time.Now())
		st.Put(ctx, store.SeenKey(s.ID, "k"), []byte("1"), time.Hour)
		st.Put(ctx, store.PrefixCursor+"x", []byte("{}"), 0)
	}

	// Re-import with a change: options overwritten, state kept.
	f2 := mustRead(t, strings.Replace(seed, "[Snow Goose]", "[Snow Goose, Ross's Goose]", 1))
	d, _ = Plan(ctx, svc, f2, false)
	if len(d.Changes) != 1 || d.Changes[0].Kind != "update" || d.Unchanged != 1 {
		t.Fatalf("%+v", d)
	}
	if _, err := Apply(ctx, svc, f2, false, "test"); err != nil {
		t.Fatal(err)
	}
	all, _ = svc.List(ctx)
	for _, s := range all {
		if s.BaselinedAt == nil {
			t.Fatal("re-import lost baseline")
		}
		if ok, _ := store.Exists(ctx, st, store.SeenKey(s.ID, "k")); !ok {
			t.Fatal("re-import lost seen keys")
		}
	}
	if ok, _ := store.Exists(ctx, st, store.PrefixCursor+"x"); !ok {
		t.Fatal("cursor lost")
	}
}

func TestPrune(t *testing.T) {
	ctx := context.Background()
	svc := subs.New(memory.New())
	Apply(ctx, svc, mustRead(t, seed), false, "t")
	only := mustRead(t, `
subscriptions:
  - guild: "1"
    channel: "10"
    source: ebird-notable
    query: {region: US-IL}
    ignore: {list: us-il}
`)
	d, _ := Plan(ctx, svc, only, false)
	if d.Untouched != 1 || len(d.Changes) != 0 {
		t.Fatalf("without prune, missing subs are untouched: %+v", d)
	}
	Apply(ctx, svc, only, false, "t")
	if all, _ := svc.List(ctx); len(all) != 2 {
		t.Fatal("non-prune import deleted something")
	}
	d, _ = Plan(ctx, svc, only, true)
	if len(d.Changes) != 1 || d.Changes[0].Kind != "prune" {
		t.Fatalf("%+v", d)
	}
	Apply(ctx, svc, only, true, "t")
	if all, _ := svc.List(ctx); len(all) != 1 {
		t.Fatal("prune didn't delete")
	}
}

func TestExportStableAndRoundTrips(t *testing.T) {
	ctx := context.Background()
	svc := subs.New(memory.New())
	Apply(ctx, svc, mustRead(t, seed), false, "t")
	svc.AllowGuild(ctx, "2", "admin", 0)
	svc.AllowGuild(ctx, "1", "admin", 3)

	var a, b bytes.Buffer
	if err := Export(ctx, svc, &a); err != nil {
		t.Fatal(err)
	}
	Export(ctx, svc, &b)
	if a.String() != b.String() {
		t.Fatal("export not stable")
	}
	if strings.Index(a.String(), "US-IL") > strings.Index(a.String(), "US-MO") {
		t.Fatalf("export not sorted:\n%s", a.String())
	}
	// Round trip into a fresh store.
	svc2 := subs.New(memory.New())
	f, err := Read(&a)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, svc2, f, false, "t"); err != nil {
		t.Fatal(err)
	}
	var c bytes.Buffer
	Export(ctx, svc2, &c)
	// AllowedAt differs (re-allowed now) but subscriptions and IDs should match.
	subsPart := func(s string) string { return s[strings.Index(s, "subscriptions:"):] }
	if subsPart(c.String()) != subsPart(b.String()) {
		t.Fatalf("round trip mismatch:\n%s\nvs\n%s", c.String(), b.String())
	}
	g, _ := svc2.GetGuild(ctx, "1")
	if g == nil || g.SubscriptionCap != 3 {
		t.Fatalf("guild cap not imported: %+v", g)
	}
}

func TestValidate(t *testing.T) {
	f, _ := Read(strings.NewReader(`
subscriptions:
  - {guild: "1", channel: "10", source: ebird-notable, query: {region: US-IL}, ignore: {list: none}}
  - {guild: "1", channel: "10", source: ebird-notable, query: {region: US-IL}, ignore: {list: us-il}}
`))
	if err := f.Validate(nil); err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	if _, err := Read(strings.NewReader("subscriptions:\n  - {gild: x}\n")); err == nil {
		t.Fatal("unknown fields must be rejected")
	}
	f = File{Subscriptions: []Subscription{{Guild: "1", Channel: "2", Source: "x", Status: "bogus"}}}
	if f.Validate(nil) == nil {
		t.Fatal("bad status must be rejected")
	}
	f = File{Subscriptions: []Subscription{{Guild: "1", Channel: "CHANNEL_ID_TODO", Source: "x"}}}
	if err := f.Validate(nil); err == nil || !strings.Contains(err.Error(), "numeric") {
		t.Fatalf("placeholder channel must be rejected, got %v", err)
	}
	f = File{Guilds: []model.Guild{{ID: "my-server"}}}
	if f.Validate(nil) == nil {
		t.Fatal("non-numeric guild id must be rejected")
	}
}

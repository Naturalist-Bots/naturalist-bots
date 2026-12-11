package ebird

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/engine"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink/discord"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

var checklistNow = time.Date(2026, 1, 14, 18, 0, 0, 0, time.UTC)

type feedItem struct {
	sub, iso, loc string
}

func feedJSON(items []feedItem) string {
	var out []map[string]any
	for _, it := range items {
		out = append(out, map[string]any{
			"subId": it.sub, "userDisplayName": "Observer " + it.sub, "numSpecies": 3,
			"isoObsDate": it.iso, "obsDt": "ignored", "obsTime": "",
			"loc": map[string]any{
				"locId": "L1", "name": it.loc, "countryCode": "US",
				"subnational1Code": "US-IL", "subnational1Name": "Illinois",
				"subnational2Code": "US-IL-031", "subnational2Name": "Cook",
			},
		})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

const viewJSON = `{"subId":"%s","durationHrs":1.5,"allObsReported":true,"obsDt":"2026-01-14 08:00","userDisplayName":"x","numSpecies":3,
 "obs":[{"speciesCode":"mallar3","howManyStr":"12"},{"speciesCode":"snogoo","howManyStr":"X"},{"speciesCode":"unknown1","howManyStr":"1"}]}`

const taxonomyJSON = `[{"speciesCode":"snogoo","comName":"Snow Goose","taxonOrder":200},{"speciesCode":"mallar3","comName":"Mallard","taxonOrder":300}]`

type checklistServer struct {
	feed      string
	views     atomic.Int32
	taxonomy  atomic.Int32
	feedCalls atomic.Int32
}

func (cs *checklistServer) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/product/lists/"):
			cs.feedCalls.Add(1)
			if r.URL.Query().Get("maxResults") != "200" {
				t.Errorf("maxResults: %v", r.URL.Query())
			}
			io.WriteString(w, cs.feed)
		case strings.HasPrefix(r.URL.Path, "/v2/product/checklist/view/"):
			cs.views.Add(1)
			fmt.Fprintf(w, viewJSON, strings.TrimPrefix(r.URL.Path, "/v2/product/checklist/view/"))
		case r.URL.Path == "/v2/ref/taxonomy/ebird":
			cs.taxonomy.Add(1)
			io.WriteString(w, taxonomyJSON)
		case strings.HasPrefix(r.URL.Path, "/v2/ref/region/info/"):
			io.WriteString(w, `{"result":"Somewhere"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newChecklists(t *testing.T, cs *checklistServer) (*Checklists, *memory.Store) {
	srv := cs.start(t)
	st := memory.New()
	st.Now = func() time.Time { return checklistNow }
	c := NewChecklists(NewClient(srv.URL, "k"), st)
	c.Now = func() time.Time { return checklistNow }
	c.Taxonomy.Now = c.Now
	return c, st
}

func TestChecklistsWindowAndOrder(t *testing.T) {
	cs := &checklistServer{feed: feedJSON([]feedItem{
		{"S3", "2026-01-14 09:00", "Montrose"},
		{"S2", "2026-01-12 07:00", "Two days ago"}, // on the cutoff date: kept
		{"S1", "2026-01-11 23:59", "Too old"},
		{"S4", "2025-06-01 08:00", "Months old"},
		{"S3", "2026-01-14 09:00", "Montrose"}, // duplicate entry
	})}
	c, _ := newChecklists(t, cs)
	res, err := c.Fetch(context.Background(), model.Query{Region: "L1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, o := range res.Observations {
		ids = append(ids, o.DedupKey)
	}
	if fmt.Sprint(ids) != "[S2 S3]" {
		t.Fatalf("got %v", ids)
	}
	if cs.views.Load() != 0 {
		t.Fatalf("Fetch should leave details to Detail: %d views", cs.views.Load())
	}
	o, err := c.Detail(context.Background(), res.Observations[1])
	if err != nil {
		t.Fatal(err)
	}
	if o.Location.Name != "Montrose" || o.Observer != "Observer S3" || *o.Checklist.DurationMinutes != 90 || !o.Checklist.Complete {
		t.Fatalf("%+v %+v", o, o.Checklist)
	}
	// Taxonomic order, common names from the taxonomy, unknown codes last.
	sp := o.Checklist.Species
	if sp[0].CommonName != "Snow Goose" || sp[1].CommonName != "Mallard" || sp[2].CommonName != "unknown1" {
		t.Fatalf("species: %+v", sp)
	}

	// Asking again uses the cached view and taxonomy.
	c.Detail(context.Background(), res.Observations[1])
	if cs.views.Load() != 1 || cs.taxonomy.Load() != 1 {
		t.Fatalf("expected caching: views %d taxonomy %d", cs.views.Load(), cs.taxonomy.Load())
	}
}

func TestChecklistsOldFeedNeverPosts(t *testing.T) {
	var items []feedItem
	for i := 0; i < 200; i++ {
		items = append(items, feedItem{fmt.Sprintf("S%d", i), "2025-11-01 08:00", "Quiet hotspot"})
	}
	cs := &checklistServer{feed: feedJSON(items)}
	c, st := newChecklists(t, cs)

	sv := subs.New(st)
	sv.Now = c.Now
	sv.AllowGuild(context.Background(), "g", "t", 0)
	sv.Upsert(context.Background(), subs.UpsertRequest{GuildID: "g", ChannelID: "ch", SourceType: model.SourceEBirdChecklists, Query: model.Query{Region: "L1"}})
	var posted int
	sk := sinkFunc(func(msgs []sink.Message) { posted += len(msgs) })
	eng := engine.New(sv, st, source.Registry{model.SourceEBirdChecklists: c}, sk, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	eng.Now = c.Now

	for day := 0; day < 10; day++ { // well past the 7-day seen TTL
		if _, err := eng.PollOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		checklistNow = checklistNow.Add(24 * time.Hour)
	}
	checklistNow = time.Date(2026, 1, 14, 18, 0, 0, 0, time.UTC)
	if posted != 0 {
		t.Fatalf("old checklists posted: %d", posted)
	}
	if cs.views.Load() != 0 {
		t.Fatalf("old checklists' details fetched: %d", cs.views.Load())
	}
}

type sinkFunc func([]sink.Message)

func (f sinkFunc) Post(_ context.Context, _ sink.Target, msgs []sink.Message) []sink.Result {
	f(msgs)
	return make([]sink.Result, len(msgs))
}

func TestChecklistsValidate(t *testing.T) {
	c, _ := newChecklists(t, &checklistServer{feed: "[]"})
	for _, ok := range []string{"US-IL-031", "l123"} {
		if _, err := c.Validate(context.Background(), model.Query{Region: ok}); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"US-IL", "US"} {
		if _, err := c.Validate(context.Background(), model.Query{Region: bad}); !errors.Is(err, source.ErrInvalidQuery) {
			t.Errorf("%s should be rejected: %v", bad, err)
		}
	}
	if ValidateChecklistsOffline(model.Query{Region: "US-IL"}) == nil {
		t.Fatal("offline check should reject states")
	}
}

func TestChecklistFormatGolden(t *testing.T) {
	cs := &checklistServer{feed: feedJSON([]feedItem{{"S9", "2026-01-14 09:00", "Montrose Point Bird Sanctuary"}})}
	c, _ := newChecklists(t, cs)
	res, err := c.Fetch(context.Background(), model.Query{Region: "US-IL-031"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.Detail(context.Background(), res.Observations[0])
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "checklist.golden.json", discord.Embed(c.Format(o)))
}

func TestChecklistFormatTruncatesSpecies(t *testing.T) {
	var species []model.ChecklistEntry
	for i := 0; i < 150; i++ {
		species = append(species, model.ChecklistEntry{CommonName: fmt.Sprintf("Species %d", i), Count: "1"})
	}
	m := (&Checklists{}).Format(model.Observation{Location: model.Location{Name: "X"}, Checklist: &model.Checklist{Species: species}})
	if !strings.HasSuffix(m.Description, "…+90 more") {
		t.Fatalf("got %q", m.Description[len(m.Description)-30:])
	}
	if m.Fields[4].Value != "150" {
		t.Fatal(m.Fields[4])
	}
	if m.Fields[2].Value != "" {
		t.Fatal("no duration → empty (sanitised to —)")
	}
}

func TestFormatDuration(t *testing.T) {
	cases := map[int]string{0: "", 45: "45 min", 60: "1 h", 95: "1 h 35 min"}
	for in, want := range cases {
		v := in
		if got := formatDuration(&v); got != want {
			t.Errorf("%d: %q", in, got)
		}
	}
}

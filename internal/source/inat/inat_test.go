package inat

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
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

var update = flag.Bool("update", false, "rewrite golden files")

// fakeINat simulates /v1/observations with id_above/order/per_page semantics.
type fakeINat struct {
	mu       sync.Mutex
	obs      map[int64]bool // id → verifiable
	requests []reqRecord
	places   map[int64]int // id → admin level (-1 = null)
	volume   int
	ua       string
}

type reqRecord struct {
	path  string
	query map[string]string
}

func newFake() *fakeINat {
	return &fakeINat{obs: map[int64]bool{}, places: map[int64]int{}}
}

func (f *fakeINat) add(id int64, verifiable bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.obs[id] = verifiable
}

func (f *fakeINat) record(id int64) map[string]any {
	return map[string]any{
		"id": id, "uri": fmt.Sprintf("https://www.inaturalist.org/observations/%d", id),
		"quality_grade": "needs_id", "observed_on": "2026-05-01", "time_observed_at": "2026-05-01T09:30:00-05:00",
		"place_guess": "Cook County, IL, USA", "location": "41.9,-87.6",
		"taxon":  map[string]any{"id": 12345 + id%2, "name": "Cardinalis cardinalis", "preferred_common_name": "Northern Cardinal"},
		"user":   map[string]any{"login": "ada", "name": "Ada L"},
		"photos": []map[string]any{{"url": "https://static.inaturalist.org/photos/1/square.jpg", "attribution": "(c) Ada L, some rights reserved (CC BY-NC)"}},
	}
}

func (f *fakeINat) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := map[string]string{}
	for k, v := range r.URL.Query() {
		q[k] = v[0]
	}
	f.requests = append(f.requests, reqRecord{r.URL.Path, q})
	f.ua = r.Header.Get("User-Agent")
	switch {
	case r.URL.Path == "/v1/observations":
		if q["per_page"] == "0" {
			json.NewEncoder(w).Encode(map[string]any{"total_results": f.volume, "results": []any{}})
			return
		}
		var ids []int64
		above, _ := strconv.ParseInt(q["id_above"], 10, 64)
		for id, ver := range f.obs {
			if ver && id > above {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if q["order"] == "desc" {
			sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
		}
		per, _ := strconv.Atoi(q["per_page"])
		total := len(ids)
		if len(ids) > per {
			ids = ids[:per]
		}
		var results []map[string]any
		for _, id := range ids {
			results = append(results, f.record(id))
		}
		json.NewEncoder(w).Encode(map[string]any{"total_results": total, "results": results})
	case strings.HasPrefix(r.URL.Path, "/v1/places/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/v1/places/"), 10, 64)
		lvl, ok := f.places[id]
		if !ok {
			json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			return
		}
		var al any = lvl
		if lvl < 0 {
			al = nil
		}
		json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"id": id, "display_name": fmt.Sprintf("Place %d", id), "admin_level": al}}})
	case strings.HasPrefix(r.URL.Path, "/v1/projects/"):
		if strings.HasSuffix(r.URL.Path, "/missing") {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"results":[{"id":1}]}`)
	case strings.HasPrefix(r.URL.Path, "/v1/taxa/"):
		io.WriteString(w, `{"results":[{"id":3}]}`)
	default:
		http.NotFound(w, r)
	}
}

func newSource(t *testing.T, f *fakeINat) *Source {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "naturalist-bots-test")
	c.MinInterval = 0
	s := New(c, 500, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return s
}

var place = model.Query{PlaceID: 1}

func TestInitCursorAndFetch(t *testing.T) {
	f := newFake()
	for id := int64(1); id <= 5; id++ {
		f.add(id, true)
	}
	s := newSource(t, f)
	max, err := s.InitCursor(context.Background(), place)
	if err != nil || max != 5 {
		t.Fatalf("%d %v", max, err)
	}
	f.add(6, true)
	f.add(7, false) // casual: excluded by verifiable=true
	res, err := s.Fetch(context.Background(), place, 5)
	if err != nil || len(res.Observations) != 1 || res.Observations[0].ID != "6" || res.MaxCursor != 6 {
		t.Fatalf("%+v %v", res, err)
	}
	last := f.requests[len(f.requests)-1].query
	for k, want := range map[string]string{"place_id": "1", "verifiable": "true", "order_by": "id", "order": "asc", "id_above": "5", "per_page": "200"} {
		if last[k] != want {
			t.Errorf("%s = %q, want %q", k, last[k], want)
		}
	}
	if f.ua != "naturalist-bots-test" {
		t.Fatalf("user agent %q", f.ua)
	}
	o := res.Observations[0]
	if o.CommonName != "Northern Cardinal" || o.TaxonID == 0 || o.PhotoURLs[0] != "https://static.inaturalist.org/photos/1/medium.jpg" || o.Observer != "Ada L (ada)" {
		t.Fatalf("%+v", o)
	}
}

func TestPageBudget(t *testing.T) {
	f := newFake()
	for id := int64(1); id <= 1000; id++ {
		f.add(id, true)
	}
	s := newSource(t, f) // MaxPages = 2
	res, err := s.Fetch(context.Background(), place, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Observations) != 400 || res.Omitted != 600 || res.MaxCursor != 1000 {
		t.Fatalf("got %d obs, omitted %d, max %d", len(res.Observations), res.Omitted, res.MaxCursor)
	}
}

func TestValidate(t *testing.T) {
	f := newFake()
	f.places[1] = 10 // state
	f.places[2] = 20 // county
	f.places[3] = -1 // user-defined place (admin_level null)
	s := newSource(t, f)
	ctx := context.Background()
	check := func(q model.Query, wantErr string) {
		t.Helper()
		_, err := s.Validate(ctx, q)
		if wantErr == "" {
			if err != nil {
				t.Fatalf("%+v: %v", q, err)
			}
			return
		}
		if err == nil || !errors.Is(err, source.ErrInvalidQuery) || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("%+v: want %q, got %v", q, wantErr, err)
		}
	}
	check(model.Query{}, "place, a project")
	check(model.Query{PlaceID: 1}, "state or larger")
	check(model.Query{PlaceID: 1, TaxonID: 3}, "")
	check(model.Query{PlaceID: 2}, "")
	check(model.Query{PlaceID: 3}, "")
	check(model.Query{PlaceID: 99}, "no place 99")
	check(model.Query{ProjectID: "missing"}, "no project")
	check(model.Query{ProjectID: "Bad Slug!"}, "isn't an iNaturalist project")
	q, err := s.Validate(ctx, model.Query{ProjectID: " My-Project "})
	if err != nil || q.ProjectID != "my-project" {
		t.Fatalf("%+v %v", q, err)
	}
	f.volume = 501
	check(model.Query{PlaceID: 2}, "about 501 posts a day")
	// The volume check covers user-defined places and projects too.
	check(model.Query{PlaceID: 3}, "about 501")
	check(model.Query{ProjectID: "x"}, "about 501")
	last := f.requests[len(f.requests)-1].query
	if last["per_page"] != "0" || last["created_d1"] == "" {
		t.Fatalf("volume query: %+v", last)
	}
}

func TestThrottle(t *testing.T) {
	f := newFake()
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, "ua")
	c.MinInterval = 50 * time.Millisecond
	start := time.Now()
	for i := 0; i < 3; i++ {
		var r obsResponse
		if err := c.get(context.Background(), "/v1/observations", nil, &r); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatalf("not throttled: %v", time.Since(start))
	}
}

// End to end with the engine: the trailing cursor catches an observation that only
// became verifiable an hour after it was created.
func TestEngineCatchesLateVerifiable(t *testing.T) {
	f := newFake()
	f.add(100, true)
	s := newSource(t, f)
	st := memory.New()
	sv := subs.New(st)
	ctx := context.Background()
	sv.AllowGuild(ctx, "g", "t", 0)
	sv.Upsert(ctx, subs.UpsertRequest{GuildID: "g", ChannelID: "c", SourceType: model.SourceINat, Query: place})
	var posted []string
	sk := sinkFunc(func(msgs []sink.Message) {
		for _, m := range msgs {
			posted = append(posted, m.URL)
		}
	})
	eng := engine.New(sv, st, source.Registry{model.SourceINat: s}, sk, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	poll := func() {
		if _, err := eng.PollOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll() // baseline: cursor at 100, nothing posted
	f.add(101, false)
	f.add(102, true)
	poll()
	f.add(101, true)
	poll()
	poll()
	want := []string{"https://www.inaturalist.org/observations/102", "https://www.inaturalist.org/observations/101"}
	if fmt.Sprint(posted) != fmt.Sprint(want) {
		t.Fatalf("posted %v", posted)
	}
}

type sinkFunc func([]sink.Message)

func (f sinkFunc) Post(_ context.Context, _ sink.Target, msgs []sink.Message) []sink.Result {
	f(msgs)
	return make([]sink.Result, len(msgs))
}

func TestFormatGolden(t *testing.T) {
	s := New(nil, 0, 0, nil)
	o := rawObservation{}
	b, _ := json.Marshal(newFake().record(42))
	json.Unmarshal(b, &o)
	got, _ := json.MarshalIndent(discord.Embed(s.Format(o.toModel())), "", "  ")
	got = append(got, '\n')
	p := filepath.Join("testdata", "observation.golden.json")
	if *update {
		os.MkdirAll("testdata", 0o755)
		os.WriteFile(p, got, 0o644)
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatalf("golden mismatch:\n%s", got)
	}
	m := s.Format(model.Observation{ScientificName: "Aves"})
	if m.Title != "Aves" {
		t.Fatal(m.Title)
	}
}

func TestValidateOffline(t *testing.T) {
	if ValidateOffline(model.Query{}) == nil || ValidateOffline(model.Query{ProjectID: "a b"}) == nil {
		t.Fatal("expected errors")
	}
	if ValidateOffline(model.Query{PlaceID: 1}) != nil {
		t.Fatal("place only is fine")
	}
}

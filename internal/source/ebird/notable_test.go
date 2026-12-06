package ebird

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink/discord"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got any) {
	t.Helper()
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if string(want) != string(b) {
		t.Fatalf("%s mismatch (run with -update after checking):\n--- got\n%s\n--- want\n%s", name, b, want)
	}
}

// fixtureServer serves files from testdata by path and records requests.
func fixtureServer(t *testing.T, routes map[string]string) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r)
		file, ok := routes[r.URL.Path]
		if !ok {
			http.Error(w, `{"errors":[{"status":"400 BAD_REQUEST"}]}`, http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(file, "{") || strings.HasPrefix(file, "[") {
			w.Write([]byte(file))
			return
		}
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestNotableFetchAndFormatGolden(t *testing.T) {
	srv, reqs := fixtureServer(t, map[string]string{"/v2/data/obs/US-IL/recent/notable": "notable_us-il.json"})
	n := NewNotable(NewClient(srv.URL, "test-key"))
	res, err := n.Fetch(context.Background(), model.Query{Region: "US-IL"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	if r.Header.Get("X-eBirdApiToken") != "test-key" || r.URL.Query().Get("back") != "1" || r.URL.Query().Get("detail") != "full" {
		t.Fatalf("request: %v %v", r.URL, r.Header)
	}
	if len(res.Observations) != 4 {
		t.Fatalf("got %d", len(res.Observations))
	}
	// Oldest first; the date-only obsDt parses without panicking.
	if res.Observations[0].ObservedDisplay != "2026-01-13" || res.Observations[0].ObservedAt.IsZero() {
		t.Fatalf("first: %+v", res.Observations[0])
	}
	var embeds []any
	var keys []string
	for _, o := range res.Observations {
		embeds = append(embeds, discord.Embed(n.Format(o)))
		keys = append(keys, o.DedupKey)
	}
	golden(t, "notable_us-il.golden.json", embeds)
	golden(t, "notable_us-il.keys.golden.json", keys)
}

// TestParityWithOriginalBot pins the embed to what birding-il-discord-bots' rba_bot.py
// produced, apart from the documented differences (Yes/No instead of True/False, "—"
// for empty values, truncation).
func TestParityWithOriginalBot(t *testing.T) {
	n := NewNotable(nil)
	o := rawObservation{
		SpeciesCode: "snoowl1", ComName: "Snowy Owl", LocName: "Montrose Point", ObsDt: "2026-01-14 08:30",
		ObsValid: true, SubID: "S1", Subnational2Code: "US-IL-031", Subnational2Name: "Cook",
		Subnational1Code: "US-IL", CountryCode: "US", UserDisplayName: "Ada Lovelace",
	}.toModel(LevelSubnational1)
	e := discord.Embed(n.Format(o))
	if e.Title != "Snowy Owl | Cook County" || e.Color != 0x00ff00 {
		t.Fatalf("title/color: %q %x", e.Title, e.Color)
	}
	want := [][2]string{
		{"Observer", "Ada Lovelace"},
		{"Location", "Montrose Point"},
		{"Date", "2026-01-14 08:30"},
		{"Confirmed?", "Yes"},
		{"Check it out on eBird", "https://ebird.org/checklist/S1"},
	}
	if len(e.Fields) != len(want) {
		t.Fatalf("fields: %+v", e.Fields)
	}
	for i, w := range want {
		f := e.Fields[i]
		if f.Name != w[0] || f.Value != w[1] || f.Inline {
			t.Fatalf("field %d: %+v, want %v", i, f, w)
		}
	}
}

func TestTitlePlace(t *testing.T) {
	cook := model.Location{Name: "Montrose Point", CountryCode: "US", Subnational1Name: "Illinois",
		Subnational2Code: "US-IL-031", Subnational2Name: "Cook"}
	toronto := model.Location{Name: "Tommy Thompson Park", CountryCode: "CA", Subnational1Name: "Ontario",
		Subnational2Code: "CA-ON-TO", Subnational2Name: "Toronto"}
	noCounty := model.Location{Name: "Some Hotspot", CountryCode: "GB", Subnational1Name: "England"}
	cases := []struct {
		l     model.Location
		level RegionLevel
		want  string
	}{
		{cook, LevelCountry, "Cook County, Illinois"},
		{cook, LevelSubnational1, "Cook County"},
		{cook, LevelSubnational2, ""},
		{cook, LevelLocation, ""},
		{toronto, LevelSubnational1, "Toronto"},
		{toronto, LevelCountry, "Toronto, Ontario"},
		{noCounty, LevelSubnational1, "Some Hotspot"},
		{noCounty, LevelCountry, "England"},
		{model.Location{Name: "Bare"}, LevelCountry, "Bare"},
	}
	for _, c := range cases {
		if got := TitlePlace(c.l, c.level); got != c.want {
			t.Errorf("%s at level %d: got %q want %q", c.l.Name, c.level, got, c.want)
		}
	}
}

func TestTitleWithoutPlace(t *testing.T) {
	o := rawObservation{ComName: "Snowy Owl", LocName: "Montrose Point", Subnational2Code: "US-IL-031",
		Subnational2Name: "Cook", CountryCode: "US"}.toModel(LevelSubnational2)
	if got := NewNotable(nil).Format(o).Title; got != "Snowy Owl" {
		t.Fatalf("county subscription title: %q", got)
	}
}

func TestDedupKey(t *testing.T) {
	a := NotableDedupKey("snoowl1", "US-IL-031", "US-IL", "2026-01-14 08:30")
	b := NotableDedupKey("snoowl1", "US-IL-031", "US-IL", "2026-01-14 10:05")
	c := NotableDedupKey("snoowl1", "US-IL-031", "US-IL", "2026-01-14")
	if a != b || a != c {
		t.Fatalf("same species/county/state/day must share a key: %s %s %s", a, b, c)
	}
	if NotableDedupKey("snoowl1", "US-IL-043", "US-IL", "2026-01-14") == a {
		t.Fatal("different county must differ")
	}
	if NotableDedupKey("snoowl1", "", "US-IL", "bad") == "" {
		t.Fatal("odd obsDt must not panic")
	}
}

func TestParseRegion(t *testing.T) {
	good := map[string]RegionLevel{"US": LevelCountry, "us-il": LevelSubnational1, "US-IL-031": LevelSubnational2,
		"L123456": LevelLocation, "LA": LevelCountry, "CA-ON": LevelSubnational1, "GB-ENG-LND": LevelSubnational2, "CA-ON-TO": LevelSubnational2}
	for in, lvl := range good {
		c, l, err := ParseRegion(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if c != strings.ToUpper(in) || (l != lvl) {
			t.Errorf("%s: got %s %v", in, c, l)
		}
	}
	for _, bad := range []string{"", "U", "USA", "US-IL-0311", "../x", "US/IL", "L12a", "US-IL-031?x=1", "US-ILLI", "l 123"} {
		if _, _, err := ParseRegion(bad); err == nil || !errors.Is(err, source.ErrInvalidQuery) {
			t.Errorf("%q should be rejected, got %v", bad, err)
		}
	}
}

func TestValidate(t *testing.T) {
	srv, _ := fixtureServer(t, map[string]string{"/v2/ref/region/info/US-IL-031": `{"result":"Cook, Illinois, US"}`})
	n := NewNotable(NewClient(srv.URL, "k"))
	q, err := n.Validate(context.Background(), model.Query{Region: "us-il-031"})
	if err != nil || q.Region != "US-IL-031" {
		t.Fatalf("%v %v", q, err)
	}
	if _, err := n.Validate(context.Background(), model.Query{Region: "US-ZZ"}); !errors.Is(err, source.ErrInvalidQuery) {
		t.Fatalf("unknown region should be invalid: %v", err)
	}
}

func TestFetchErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "US-IL") {
			http.Error(w, "boom", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("{not json"))
	}))
	defer srv.Close()
	n := NewNotable(NewClient(srv.URL, "k"))
	_, err := n.Fetch(context.Background(), model.Query{Region: "US-IL"}, 0)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 503 {
		t.Fatalf("want HTTPError 503, got %v", err)
	}
	if _, err := n.Fetch(context.Background(), model.Query{Region: "US-MO"}, 0); err == nil {
		t.Fatal("bad JSON must error")
	}
}

func TestSummary(t *testing.T) {
	m := NewNotable(nil).Summary([]string{"Snowy Owl", "Snowy Owl", "Ivory Gull"}, 5)
	if m.Title != "…and 5 more notable sightings" || m.Description != "Snowy Owl, Ivory Gull, plus 2 not fetched this time" {
		t.Fatalf("%+v", m)
	}
	_ = sink.Message{}
}

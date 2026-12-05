package ignorelist

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
)

func testRegistry(t *testing.T) *Registry {
	t.Helper()
	fsys := fstest.MapFS{
		"lists/us-il.txt": {Data: []byte("Snow Goose\n\n  Mallard  \n# comment\nNorthern House Wren\n" + bom + "\n")},
		"lists/us-mo.txt": {Data: []byte(bom + "Western Cattle-Egret\r\n")},
		"lists/README":    {Data: []byte("ignored")},
	}
	r, err := Load(fsys, "lists")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLoadTrimsBlankLines(t *testing.T) {
	r := testRegistry(t)
	if got := r.Entries("us-il"); len(got) != 3 {
		t.Fatalf("blank lines, comments and BOMs must be skipped: %q", got)
	}
	if got := r.Entries("us-mo"); len(got) != 1 || got[0] != "Western Cattle-Egret" {
		t.Fatalf("BOM/CRLF: %q", got)
	}
	if strings.Join(r.Names(), ",") != "us-il,us-mo" {
		t.Fatal(r.Names())
	}
}

func TestIgnored(t *testing.T) {
	r := testRegistry(t)
	il := model.IgnoreSettings{List: "us-il"}
	cases := []struct {
		name string
		s    model.IgnoreSettings
		o    model.Observation
		want bool
	}{
		{"exact", il, model.Observation{CommonName: "Snow Goose"}, true},
		{"case", il, model.Observation{CommonName: "snow goose"}, true},
		{"parenthetical", il, model.Observation{CommonName: "Mallard (Domestic type)"}, true},
		{"hybrid not matched by parent", il, model.Observation{CommonName: "American Wigeon x Mallard (hybrid)"}, false},
		{"not listed", il, model.Observation{CommonName: "Snowy Owl"}, false},
		{"none list", model.IgnoreSettings{List: "none"}, model.Observation{CommonName: "Snow Goose"}, false},
		{"empty list name", model.IgnoreSettings{}, model.Observation{CommonName: "Snow Goose"}, false},
		{"extra by name", model.IgnoreSettings{List: "none", Extra: []string{"Snowy Owl"}}, model.Observation{CommonName: "Snowy Owl"}, true},
		{"extra by code", model.IgnoreSettings{List: "none", Extra: []string{"SNOOWL1"}}, model.Observation{CommonName: "Snowy Owl", SpeciesCode: "snoowl1"}, true},
		{"extra by taxon", model.IgnoreSettings{Extra: []string{"12345"}}, model.Observation{CommonName: "x", TaxonID: 12345}, true},
		{"unignore wins", model.IgnoreSettings{List: "us-il", Unignore: []string{"Snow Goose"}}, model.Observation{CommonName: "Snow Goose"}, false},
		{"unignore wins over extra", model.IgnoreSettings{Extra: []string{"a"}, Unignore: []string{"a"}}, model.Observation{CommonName: "A"}, false},
	}
	for _, c := range cases {
		if got := r.Ignored(c.s, c.o); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestHybridEntryNormalisation(t *testing.T) {
	r := &Registry{lists: map[string]map[string]bool{}, raw: map[string][]string{}}
	r.Add("x", []string{"American Wigeon x Mallard (hybrid)"})
	if !r.Ignored(model.IgnoreSettings{List: "x"}, model.Observation{CommonName: "American Wigeon x Mallard (hybrid)"}) {
		t.Fatal("hybrid entries should match themselves")
	}
}

func TestDefaultFor(t *testing.T) {
	r := testRegistry(t)
	cases := map[string]string{"US-IL": "us-il", "US-IL-031": "us-il", "US-MO-510": "us-mo", "US-WI": None, "US": None, "L123": None}
	for in, want := range cases {
		if got := r.DefaultFor(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestEmbeddedListsLoad(t *testing.T) {
	r, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"us-il", "us-mo"} {
		if len(r.Entries(name)) < 100 {
			t.Fatalf("%s looks empty: %d", name, len(r.Entries(name)))
		}
		for _, e := range r.Entries(name) {
			if strings.TrimSpace(e) != e || e == "" {
				t.Fatalf("%s has an untrimmed entry %q", name, e)
			}
		}
	}
}

func TestUnknownAgainstFixture(t *testing.T) {
	b, err := os.ReadFile("testdata/taxonomy-sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var tax []TaxonEntry
	if err := json.Unmarshal(b, &tax); err != nil {
		t.Fatal(err)
	}
	got := Unknown([]string{"Snow Goose", "mallard", "House Wren", "Cattle Egret", "Northern Yellow Warbler", "snogoo"}, tax)
	if strings.Join(got, "|") != "Cattle Egret|House Wren" {
		t.Fatalf("got %v", got)
	}
}

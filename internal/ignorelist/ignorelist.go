// Package ignorelist loads regional ignore lists and decides whether an observation is ignored.
package ignorelist

import (
	"bufio"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/lists"
)

// None is the list name meaning "no list".
const None = "none"

// bom is a UTF-8 byte order mark, stripped from the start of list lines.
const bom = string(rune(0xFEFF))

// Registry holds named lists.
type Registry struct {
	lists map[string]map[string]bool
	raw   map[string][]string
}

// Embedded loads the lists compiled into the binary.
func Embedded() (*Registry, error) {
	return Load(lists.EBird, "ebird")
}

// MustEmbedded is Embedded that panics on error (the lists are compiled in, so errors are bugs).
func MustEmbedded() *Registry {
	r, err := Embedded()
	if err != nil {
		panic(err)
	}
	return r
}

// Load reads every *.txt file in dir of fsys; the list name is the file name without extension.
func Load(fsys fs.FS, dir string) (*Registry, error) {
	r := &Registry{lists: map[string]map[string]bool{}, raw: map[string][]string{}}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".txt" {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".txt")
		f, err := fsys.Open(path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		names, err := ParseList(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		r.Add(name, names)
	}
	return r, nil
}

// Add registers a list (used by Load and by tests).
func (r *Registry) Add(name string, entries []string) {
	set := map[string]bool{}
	for _, n := range entries {
		set[Normalize(n)] = true
	}
	r.lists[name] = set
	r.raw[name] = entries
}

// ParseList reads one entry per line, trimming whitespace and skipping blank lines and # comments.
func ParseList(rd interface{ Read([]byte) (int, error) }) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(rd)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), bom))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out, sc.Err()
}

// Names returns the available list names, sorted.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.lists))
	for n := range r.lists {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Has reports whether a list exists (None always exists).
func (r *Registry) Has(name string) bool {
	if name == None {
		return true
	}
	_, ok := r.lists[name]
	return ok
}

// Entries returns a list's raw entries.
func (r *Registry) Entries(name string) []string { return r.raw[name] }

// DefaultFor picks the list matching an eBird region's state prefix
// (US-IL-031 → us-il), or None.
func (r *Registry) DefaultFor(region string) string {
	parts := strings.Split(region, "-")
	if len(parts) >= 2 {
		name := strings.ToLower(parts[0] + "-" + parts[1])
		if _, ok := r.lists[name]; ok {
			return name
		}
	}
	return None
}

// Normalize prepares a name for comparison: cut at "(", trim, lower-case.
// "American Wigeon x Mallard (hybrid)" → "american wigeon x mallard".
func Normalize(name string) string {
	if i := strings.Index(name, "("); i >= 0 {
		name = name[:i]
	}
	return strings.ToLower(strings.TrimSpace(name))
}

// candidates are the forms of an observation an entry can match.
func candidates(o model.Observation) []string {
	var c []string
	if o.CommonName != "" {
		c = append(c, Normalize(o.CommonName))
	}
	if o.SpeciesCode != "" {
		c = append(c, strings.ToLower(o.SpeciesCode))
	}
	if o.TaxonID != 0 {
		c = append(c, strconv.FormatInt(o.TaxonID, 10))
	}
	return c
}

func inSet(cands []string, entries []string) bool {
	for _, e := range entries {
		ne := Normalize(e)
		for _, c := range cands {
			if c == ne {
				return true
			}
		}
	}
	return false
}

// Ignored reports whether o should be skipped under settings. Unignore wins over
// extra ignores, which win over the list. Entries match a common name (normalised),
// an eBird species code, or an iNat taxon ID.
func (r *Registry) Ignored(settings model.IgnoreSettings, o model.Observation) bool {
	cands := candidates(o)
	if inSet(cands, settings.Unignore) {
		return false
	}
	if inSet(cands, settings.Extra) {
		return true
	}
	if settings.List == "" || settings.List == None {
		return false
	}
	set := r.lists[settings.List]
	for _, c := range cands {
		if set[c] {
			return true
		}
	}
	return false
}

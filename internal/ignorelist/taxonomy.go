package ignorelist

import "sort"

// TaxonEntry is the part of an eBird taxonomy entry we check against.
type TaxonEntry struct {
	ComName     string `json:"comName"`
	SpeciesCode string `json:"speciesCode"`
}

// Unknown returns the entries of a list that match no taxonomy entry (by normalised
// common name or species code), sorted. These are usually names changed by a taxonomy update.
func Unknown(entries []string, taxonomy []TaxonEntry) []string {
	known := make(map[string]bool, len(taxonomy)*2)
	for _, t := range taxonomy {
		known[Normalize(t.ComName)] = true
		if t.SpeciesCode != "" {
			known[Normalize(t.SpeciesCode)] = true
		}
	}
	var out []string
	for _, e := range entries {
		if !known[Normalize(e)] {
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

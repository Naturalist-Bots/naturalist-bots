package ebird

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

const (
	taxonomyKey = store.PrefixCache + "taxonomy"
	taxonomyTTL = 30 * 24 * time.Hour
)

// Taxon is the part of the eBird taxonomy the checklists feed needs.
type Taxon struct {
	ComName    string  `json:"c"`
	TaxonOrder float64 `json:"o"`
}

// Taxonomy loads the eBird taxonomy, caching it in the store for 30 days.
type Taxonomy struct {
	Client *Client
	Store  store.Store

	mu     sync.Mutex
	byCode map[string]Taxon
	loaded time.Time
	Now    func() time.Time
}

// NewTaxonomy returns a taxonomy cache.
func NewTaxonomy(c *Client, st store.Store) *Taxonomy {
	return &Taxonomy{Client: c, Store: st, Now: time.Now}
}

// Get returns species code → taxon.
func (t *Taxonomy) Get(ctx context.Context) (map[string]Taxon, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byCode != nil && t.Now().Sub(t.loaded) < 24*time.Hour {
		return t.byCode, nil
	}
	if cached, err := store.GetJSON[map[string]Taxon](ctx, t.Store, taxonomyKey); err == nil && len(cached) > 0 {
		t.byCode, t.loaded = cached, t.Now()
		return cached, nil
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	var raw []struct {
		SpeciesCode string  `json:"speciesCode"`
		ComName     string  `json:"comName"`
		TaxonOrder  float64 `json:"taxonOrder"`
	}
	if err := t.Client.get(ctx, "/v2/ref/taxonomy/ebird", url.Values{"fmt": {"json"}}, &raw); err != nil {
		if t.byCode != nil {
			return t.byCode, nil // stale beats nothing
		}
		return nil, err
	}
	m := make(map[string]Taxon, len(raw))
	for _, r := range raw {
		m[r.SpeciesCode] = Taxon{ComName: r.ComName, TaxonOrder: r.TaxonOrder}
	}
	if err := store.PutJSON(ctx, t.Store, taxonomyKey, m, taxonomyTTL); err != nil {
		return nil, err
	}
	t.byCode, t.loaded = m, t.Now()
	return m, nil
}

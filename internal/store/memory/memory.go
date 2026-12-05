// Package memory is an in-memory store for tests.
package memory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

type entry struct {
	val     []byte
	expires time.Time // zero = never
}

// Store is an in-memory store.Store.
type Store struct {
	mu  sync.Mutex
	m   map[string]entry
	Now func() time.Time
}

// New returns an empty store.
func New() *Store {
	return &Store{m: map[string]entry{}, Now: time.Now}
}

func (s *Store) live(e entry) bool {
	return e.expires.IsZero() || s.Now().Before(e.expires)
}

func (s *Store) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	if !ok || !s.live(e) {
		return nil, store.ErrNotFound
	}
	return append([]byte(nil), e.val...), nil
}

func (s *Store) Put(_ context.Context, key string, val []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := entry{val: append([]byte(nil), val...)}
	if ttl > 0 {
		e.expires = s.Now().Add(ttl)
	}
	s.m[key] = e
	return nil
}

func (s *Store) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}

func (s *Store) List(_ context.Context, prefix string) ([]store.KV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.KV
	for k, e := range s.m {
		if strings.HasPrefix(k, prefix) && s.live(e) {
			out = append(out, store.KV{Key: k, Value: append([]byte(nil), e.val...)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *Store) Update(_ context.Context, key string, fn func([]byte) ([]byte, error)) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	if !ok || !s.live(e) {
		return false, nil
	}
	nv, err := fn(append([]byte(nil), e.val...))
	if err != nil {
		return true, err
	}
	e.val = nv
	s.m[key] = e
	return true, nil
}

func (s *Store) Sweep(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.m {
		if !s.live(e) {
			delete(s.m, k)
		}
	}
	return nil
}

func (s *Store) Close() error { return nil }

var _ store.Store = (*Store)(nil)

// Package storetest is a conformance suite run against every store implementation.
package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

// Clock is a settable clock shared with the store under test.
type Clock struct{ T time.Time }

func (c *Clock) Now() time.Time { return c.T }

// Run exercises a store. newStore must return a fresh store using clock.Now for time.
func Run(t *testing.T, newStore func(t *testing.T, clock *Clock) store.Store) {
	ctx := context.Background()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("get missing", func(t *testing.T) {
		s := newStore(t, &Clock{T: start})
		if _, err := s.Get(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
	})

	t.Run("put get delete", func(t *testing.T) {
		s := newStore(t, &Clock{T: start})
		must(t, s.Put(ctx, "a", []byte("1"), 0))
		must(t, s.Put(ctx, "a", []byte("2"), 0))
		got, err := s.Get(ctx, "a")
		must(t, err)
		if string(got) != "2" {
			t.Fatalf("got %q", got)
		}
		must(t, s.Delete(ctx, "a"))
		if _, err := s.Get(ctx, "a"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("want ErrNotFound after delete, got %v", err)
		}
	})

	t.Run("ttl", func(t *testing.T) {
		c := &Clock{T: start}
		s := newStore(t, c)
		must(t, s.Put(ctx, "seen/x", []byte("1"), time.Hour))
		must(t, s.Put(ctx, "keep", []byte("1"), 0))
		c.T = start.Add(59 * time.Minute)
		if _, err := s.Get(ctx, "seen/x"); err != nil {
			t.Fatalf("should still be live: %v", err)
		}
		c.T = start.Add(61 * time.Minute)
		if _, err := s.Get(ctx, "seen/x"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("should be expired, got %v", err)
		}
		kvs, err := s.List(ctx, "")
		must(t, err)
		if len(kvs) != 1 || kvs[0].Key != "keep" {
			t.Fatalf("list should hide expired keys: %+v", kvs)
		}
		if found, _ := s.Update(ctx, "seen/x", func(b []byte) ([]byte, error) { return b, nil }); found {
			t.Fatal("update should not find expired key")
		}
		must(t, s.Sweep(ctx))
		c.T = start // even going back in time, the swept key is gone
		if _, err := s.Get(ctx, "seen/x"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("swept key should be gone, got %v", err)
		}
	})

	t.Run("list prefix", func(t *testing.T) {
		s := newStore(t, &Clock{T: start})
		for _, k := range []string{"sub/b", "sub/a", "subx", "seen/a/1", "su"} {
			must(t, s.Put(ctx, k, []byte(k), 0))
		}
		kvs, err := s.List(ctx, "sub/")
		must(t, err)
		if len(kvs) != 2 || kvs[0].Key != "sub/a" || kvs[1].Key != "sub/b" {
			t.Fatalf("got %+v", kvs)
		}
	})

	t.Run("update", func(t *testing.T) {
		s := newStore(t, &Clock{T: start})
		called := false
		found, err := s.Update(ctx, "missing", func(b []byte) ([]byte, error) { called = true; return b, nil })
		must(t, err)
		if found || called {
			t.Fatal("update on missing key must be a no-op")
		}
		if _, err := s.Get(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("update must not create the key")
		}
		must(t, s.Put(ctx, "k", []byte("a"), 0))
		found, err = s.Update(ctx, "k", func(b []byte) ([]byte, error) { return append(b, 'b'), nil })
		must(t, err)
		if !found {
			t.Fatal("should be found")
		}
		got, _ := s.Get(ctx, "k")
		if string(got) != "ab" {
			t.Fatalf("got %q", got)
		}
		boom := errors.New("boom")
		_, err = s.Update(ctx, "k", func(b []byte) ([]byte, error) { return []byte("zzz"), boom })
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
		got, _ = s.Get(ctx, "k")
		if string(got) != "ab" {
			t.Fatalf("failed update must not write, got %q", got)
		}
	})

	t.Run("json helpers", func(t *testing.T) {
		s := newStore(t, &Clock{T: start})
		type v struct{ N int }
		must(t, store.PutJSON(ctx, s, "j/1", v{1}, 0))
		must(t, store.PutJSON(ctx, s, "j/2", v{2}, 0))
		found, err := store.UpdateJSON(ctx, s, "j/1", func(x *v) error { x.N += 10; return nil })
		must(t, err)
		if !found {
			t.Fatal("not found")
		}
		all, err := store.ListJSON[v](ctx, s, "j/")
		must(t, err)
		if len(all) != 2 || all[0].N != 11 || all[1].N != 2 {
			t.Fatalf("got %+v", all)
		}
		must(t, store.DeletePrefix(ctx, s, "j/"))
		all, _ = store.ListJSON[v](ctx, s, "j/")
		if len(all) != 0 {
			t.Fatalf("got %+v", all)
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

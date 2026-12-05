package store_test

import (
	"path/filepath"
	"testing"

	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/sqlite"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/storetest"
)

func TestMemory(t *testing.T) {
	storetest.Run(t, func(t *testing.T, c *storetest.Clock) store.Store {
		s := memory.New()
		s.Now = c.Now
		return s
	})
}

func TestSQLite(t *testing.T) {
	storetest.Run(t, func(t *testing.T, c *storetest.Clock) store.Store {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatal(err)
		}
		s.Now = c.Now
		t.Cleanup(func() { s.Close() })
		return s
	})
}

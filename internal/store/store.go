// Package store defines a minimal key-value store used for all persistent state.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrNotFound is returned by Get when a key is missing or expired.
var ErrNotFound = errors.New("store: not found")

// KV is a key and its value.
type KV struct {
	Key   string
	Value []byte
}

// Store is a minimal key-value store. Values are opaque bytes (JSON by convention).
// Expired keys behave as if they don't exist.
type Store interface {
	Get(ctx context.Context, key string) ([]byte, error)
	// Put writes a value. A ttl of 0 means no expiry.
	Put(ctx context.Context, key string, val []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	// List returns all live keys with the given prefix, sorted by key.
	List(ctx context.Context, prefix string) ([]KV, error)
	// Update runs a read-modify-write of an existing key in one transaction, keeping its expiry.
	// If the key doesn't exist, fn isn't called and found is false.
	Update(ctx context.Context, key string, fn func(old []byte) ([]byte, error)) (found bool, err error)
	// Sweep removes expired keys.
	Sweep(ctx context.Context) error
	Close() error
}

// GetJSON reads and decodes a JSON value.
func GetJSON[T any](ctx context.Context, s Store, key string) (T, error) {
	var v T
	b, err := s.Get(ctx, key)
	if err != nil {
		return v, err
	}
	err = json.Unmarshal(b, &v)
	return v, err
}

// PutJSON encodes and writes a JSON value.
func PutJSON(ctx context.Context, s Store, key string, v any, ttl time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Put(ctx, key, b, ttl)
}

// UpdateJSON runs a typed read-modify-write. It returns found=false (and doesn't call fn) if the key is missing.
func UpdateJSON[T any](ctx context.Context, s Store, key string, fn func(v *T) error) (bool, error) {
	return s.Update(ctx, key, func(old []byte) ([]byte, error) {
		var v T
		if err := json.Unmarshal(old, &v); err != nil {
			return nil, err
		}
		if err := fn(&v); err != nil {
			return nil, err
		}
		return json.Marshal(&v)
	})
}

// ListJSON decodes every value under a prefix.
func ListJSON[T any](ctx context.Context, s Store, prefix string) ([]T, error) {
	kvs, err := s.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(kvs))
	for _, kv := range kvs {
		var v T
		if err := json.Unmarshal(kv.Value, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// DeletePrefix deletes every key under a prefix.
func DeletePrefix(ctx context.Context, s Store, prefix string) error {
	kvs, err := s.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, kv := range kvs {
		if err := s.Delete(ctx, kv.Key); err != nil {
			return err
		}
	}
	return nil
}

// Exists reports whether a key is present.
func Exists(ctx context.Context, s Store, key string) (bool, error) {
	_, err := s.Get(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Key prefixes.
const (
	PrefixSub    = "sub/"
	PrefixSeen   = "seen/"
	PrefixCursor = "cursor/"
	PrefixCache  = "cache/"
	PrefixGuild  = "guild/"
)

// SeenKey is the key recording that a subscription has handled an item.
func SeenKey(subID, dedupKey string) string { return PrefixSeen + subID + "/" + dedupKey }

// SeenPrefix covers all seen keys of a subscription.
func SeenPrefix(subID string) string { return PrefixSeen + subID + "/" }

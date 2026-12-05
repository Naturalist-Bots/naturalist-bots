// Package app wires configuration, storage, sources and sinks together for the CLI.
package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/config"
	"github.com/Naturalist-Bots/naturalist-bots/internal/engine"
	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/portable"
	"github.com/Naturalist-Bots/naturalist-bots/internal/secrets"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/sqlite"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

// SourcesFunc builds the source registry. It's a variable so tests can swap in fakes.
type SourcesFunc func(ctx context.Context, cfg config.Config, res *secrets.Resolver, st store.Store, log *slog.Logger) (source.Registry, error)

// App holds the wired-up components.
type App struct {
	Cfg     config.Config
	Log     *slog.Logger
	Store   store.Store
	Subs    *subs.Service
	Ignore  *ignorelist.Registry
	Secrets *secrets.Resolver
}

// NewLogger builds the process logger.
func NewLogger(cfg config.Config, w io.Writer) *slog.Logger {
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, nil))
	}
	return slog.New(slog.NewTextHandler(w, nil))
}

// Open opens the store and core services. If inMemory is set, a throwaway store is used.
func Open(cfg config.Config, log *slog.Logger, inMemory bool) (*App, error) {
	ig, err := ignorelist.Embedded()
	if err != nil {
		return nil, err
	}
	var st store.Store
	if inMemory {
		st = memory.New()
	} else {
		s, err := sqlite.Open(cfg.Store.Path)
		if err != nil {
			return nil, fmt.Errorf("open store %s: %w", cfg.Store.Path, err)
		}
		st = s
	}
	sv := subs.New(st)
	if cfg.DefaultGuildCap > 0 {
		sv.GuildCap = cfg.DefaultGuildCap
	}
	return &App{Cfg: cfg, Log: log, Store: st, Subs: sv, Ignore: ig, Secrets: secrets.NewResolver()}, nil
}

// Close releases resources.
func (a *App) Close() error {
	a.Secrets.Close()
	return a.Store.Close()
}

// Engine builds a poll engine.
func (a *App) Engine(sources source.Registry, sk sink.Sink) *engine.Engine {
	e := engine.New(a.Subs, a.Store, sources, sk, a.Ignore, a.Log)
	if a.Cfg.Poll.MaxPostsPerPoll > 0 {
		e.MaxPostsPerPoll = a.Cfg.Poll.MaxPostsPerPoll
	}
	if a.Cfg.Heartbeat.URL != "" {
		e.Heartbeat = HTTPHeartbeat(a.Cfg.Heartbeat.URL)
	}
	return e
}

// HTTPHeartbeat returns a heartbeat that GETs url.
func HTTPHeartbeat(url string) func(ctx context.Context) error {
	client := &http.Client{Timeout: 10 * time.Second}
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("heartbeat: HTTP %d", resp.StatusCode)
		}
		return nil
	}
}

// PrepareDryRun copies subscriptions into a throwaway app for a preview poll. If file is
// non-nil its subscriptions (and their guilds) are used; otherwise the real store's
// subscriptions, allowlist and seen keys are copied. Every subscription is marked
// baselined so current results that haven't been posted show up.
func PrepareDryRun(ctx context.Context, real store.Store, dry *App, file *portable.File) error {
	if file != nil {
		if _, err := portable.Apply(ctx, dry.Subs, *file, false, "dry-run"); err != nil {
			return err
		}
		for _, s := range file.Subscriptions {
			if _, _, err := dry.Subs.AllowGuild(ctx, s.Guild, "dry-run", 0); err != nil {
				return err
			}
		}
	} else if real != nil {
		for _, prefix := range []string{store.PrefixSub, store.PrefixGuild, store.PrefixSeen, store.PrefixCursor, store.PrefixCache} {
			kvs, err := real.List(ctx, prefix)
			if err != nil {
				return err
			}
			for _, kv := range kvs {
				ttl := time.Duration(0)
				if prefix == store.PrefixSeen {
					ttl = engine.DefaultSeenTTL
				}
				if err := dry.Store.Put(ctx, kv.Key, kv.Value, ttl); err != nil {
					return err
				}
			}
		}
	}
	all, err := dry.Subs.List(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, s := range all {
		if s.Status == model.StatusActive && s.BaselinedAt == nil {
			if err := dry.Subs.MarkBaselined(ctx, s.ID, now); err != nil {
				return err
			}
		}
	}
	return nil
}

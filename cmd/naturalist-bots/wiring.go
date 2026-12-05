package main

import (
	"context"
	"log/slog"

	"github.com/Naturalist-Bots/naturalist-bots/internal/config"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/secrets"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

func defaultDeps() deps {
	return deps{sources: buildSources}
}

func buildSources(ctx context.Context, cfg config.Config, res *secrets.Resolver, st store.Store, log *slog.Logger) (source.Registry, error) {
	return source.Registry{}, nil
}

// validateQuery is the offline check used for import files.
func validateQuery(sourceType string, q model.Query) error {
	return nil
}

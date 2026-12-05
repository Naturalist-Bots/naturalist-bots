package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/app"
	"github.com/Naturalist-Bots/naturalist-bots/internal/config"
	"github.com/Naturalist-Bots/naturalist-bots/internal/discordbot"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/secrets"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink/discord"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source/ebird"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source/inat"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

func defaultDeps() deps {
	return deps{sources: buildSources, liveSink: restSink, runBot: discordbot.Run}
}

func buildSources(ctx context.Context, cfg config.Config, res *secrets.Resolver, st store.Store, log *slog.Logger) (source.Registry, error) {
	key, err := res.Resolve(ctx, cfg.EBird.APIKey)
	if err != nil {
		return nil, fmt.Errorf("ebird.api_key: %w", err)
	}
	client := ebird.NewClient(cfg.EBird.BaseURL, key)
	return source.Registry{
		model.SourceEBirdNotable:    ebird.NewNotable(client),
		model.SourceEBirdChecklists: ebird.NewChecklists(client, st),
		model.SourceINat: inat.New(inat.NewClient(cfg.INat.BaseURL, cfg.INat.UserAgent),
			cfg.INat.VolumeThreshold, cfg.INat.MaxPagesPerPoll, log),
	}, nil
}

// restSink posts over Discord's REST API without opening a gateway session.
func restSink(ctx context.Context, a *app.App) (sink.Sink, func(), error) {
	token, err := a.Secrets.Resolve(ctx, a.Cfg.Discord.Token)
	if err != nil {
		return nil, nil, fmt.Errorf("discord.token: %w", err)
	}
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, nil, err
	}
	return discord.New(s), func() {}, nil
}

// validateQuery is the offline check used for import files.
func validateQuery(sourceType string, q model.Query) error {
	switch sourceType {
	case model.SourceEBirdNotable:
		return ebird.ValidateOffline(q)
	case model.SourceEBirdChecklists:
		return ebird.ValidateChecklistsOffline(q)
	case model.SourceINat:
		return inat.ValidateOffline(q)
	default:
		return nil
	}
}

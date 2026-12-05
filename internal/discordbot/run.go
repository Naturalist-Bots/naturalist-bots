package discordbot

import (
	"context"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/app"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink/discord"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// Run connects to Discord, registers commands, and polls until ctx is cancelled.
func Run(ctx context.Context, a *app.App, sources source.Registry) error {
	token, err := a.Secrets.Resolve(ctx, a.Cfg.Discord.Token)
	if err != nil {
		return fmt.Errorf("discord.token: %w", err)
	}
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return err
	}
	// Only the Guilds intent: no privileged intents are needed.
	s.Identify.Intents = discordgo.IntentsGuilds
	s.StateEnabled = true

	eng := a.Engine(sources, discord.New(s))
	bot := &Bot{
		API:              s,
		Subs:             a.Subs,
		Engine:           eng,
		Sources:          sources,
		Ignore:           a.Ignore,
		Log:              a.Log,
		HomeGuildID:      a.Cfg.Discord.HomeGuildID,
		RequestAccessURL: a.Cfg.Discord.RequestAccessURL,
		TeamMembers:      map[string]bool{},
		BotPerms: func(channelID string) (int64, error) {
			if s.State.User == nil {
				return 0, fmt.Errorf("not ready")
			}
			return s.State.UserChannelPermissions(s.State.User.ID, channelID)
		},
		ChannelName: func(channelID string) string {
			if c, err := s.State.Channel(channelID); err == nil {
				return c.Name
			}
			return ""
		},
	}
	s.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) { bot.HandleInteraction(i.Interaction) })
	s.AddHandler(func(_ *discordgo.Session, r *discordgo.Ready) { bot.OnReady(r) })
	s.AddHandler(func(_ *discordgo.Session, g *discordgo.GuildDelete) { bot.OnGuildDelete(g) })
	s.AddHandler(func(_ *discordgo.Session, g *discordgo.GuildCreate) { bot.OnGuildCreate(g) })

	if err := s.Open(); err != nil {
		return fmt.Errorf("open gateway: %w", err)
	}
	defer s.Close()

	appInfo, err := s.Application("@me")
	if err != nil {
		return fmt.Errorf("read application info: %w", err)
	}
	if appInfo.Team != nil {
		for _, m := range appInfo.Team.Members {
			if m.User != nil && m.MembershipState == discordgo.MembershipStateAccepted {
				bot.TeamMembers[m.User.ID] = true
			}
		}
	} else if appInfo.Owner != nil {
		bot.TeamMembers[appInfo.Owner.ID] = true
	}

	types := map[string]bool{}
	for t := range sources {
		types[t] = true
	}
	if _, err := s.ApplicationCommandBulkOverwrite(appInfo.ID, "", GlobalCommands(a.Ignore, types)); err != nil {
		return fmt.Errorf("register commands: %w", err)
	}
	if a.Cfg.Discord.HomeGuildID != "" {
		if _, err := s.ApplicationCommandBulkOverwrite(appInfo.ID, a.Cfg.Discord.HomeGuildID, AdminCommands()); err != nil {
			return fmt.Errorf("register admin commands in home guild: %w", err)
		}
	} else {
		a.Log.Warn("discord.home_guild_id is not set: /admin is unavailable, so no server can be enabled")
	}
	a.Log.Info("connected to Discord", "application", appInfo.ID, "team_members", len(bot.TeamMembers))

	done := make(chan struct{})
	go func() {
		defer close(done)
		eng.Run(ctx, time.Duration(a.Cfg.Poll.Interval), a.Cfg.PerTypeIntervals())
	}()
	<-ctx.Done()
	a.Log.Info("shutting down")
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		a.Log.Warn("poll loop didn't stop within 30s")
	}
	return nil
}

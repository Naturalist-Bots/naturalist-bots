package discordbot

import (
	"context"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
)

// OnReady reconciles membership: subscriptions in guilds missing from READY were
// removed while the bot was offline, so they're paused as "removed".
func (b *Bot) OnReady(r *discordgo.Ready) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	present := map[string]bool{}
	for _, g := range r.Guilds {
		present[g.ID] = true
	}
	paused, err := b.Subs.ReconcileGuilds(ctx, present)
	if err != nil {
		b.log().Error("reconcile guilds on READY", "err", err)
		return
	}
	for _, g := range paused {
		b.log().Info("paused subscriptions: bot is no longer in server", "guild", g)
	}
	b.log().Info("ready", "guilds", len(r.Guilds))
}

// OnGuildDelete pauses a guild's subscriptions when the bot is removed. An outage
// (unavailable: true) changes nothing.
func (b *Bot) OnGuildDelete(g *discordgo.GuildDelete) {
	if g.Guild == nil || g.Unavailable {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := b.Subs.PauseGuild(ctx, g.ID, model.PauseRemoved)
	if err != nil {
		b.log().Error("pause subscriptions after removal", "guild", g.ID, "err", err)
		return
	}
	if n > 0 {
		b.log().Info("bot removed from server; paused subscriptions", "guild", g.ID, "count", n)
	}
}

// OnGuildCreate resumes subscriptions that were paused because the bot was removed,
// with a fresh baseline so the backlog isn't posted.
func (b *Bot) OnGuildCreate(g *discordgo.GuildCreate) {
	if g.Guild == nil || g.Unavailable {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids, err := b.Subs.ResumeGuild(ctx, g.ID, model.PauseRemoved)
	if err != nil {
		b.log().Error("resume subscriptions after re-invite", "guild", g.ID, "err", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	b.log().Info("bot re-invited; resumed subscriptions", "guild", g.ID, "count", len(ids))
	for _, id := range ids {
		if err := b.Engine.Baseline(ctx, id); err != nil {
			b.log().Warn("baseline after re-invite failed; the poll loop will retry", "sub", id, "err", err)
		}
	}
}

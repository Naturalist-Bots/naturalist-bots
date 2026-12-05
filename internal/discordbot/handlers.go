package discordbot

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

var sourceNames = map[string]string{
	model.SourceEBirdNotable:    "eBird notable sightings",
	model.SourceEBirdChecklists: "eBird checklists",
	model.SourceINat:            "iNaturalist observations",
}

func (b *Bot) cmdSubscribe(ctx context.Context, i *discordgo.Interaction, data discordgo.ApplicationCommandInteractionData) (string, error) {
	typ, opts := subcommand(data)
	src, ok := b.Sources.Get(typ)
	if !ok {
		return "", userErr("That feed isn't available on this bot.")
	}

	if missing := RequiredChannelPerms &^ i.AppPermissions; missing != 0 {
		return "", userErr("I can't post here: I need %s in <#%s>. Fix the channel permissions and try again.",
			describePerms(missing), i.ChannelID)
	}

	var q model.Query
	ignore := model.IgnoreSettings{List: ignorelist.None}
	switch typ {
	case model.SourceEBirdNotable:
		q.Region = optString(opts, optRegion)
	case model.SourceEBirdChecklists:
		q.Region = optString(opts, optLocation)
	case model.SourceINat:
		q.PlaceID = optInt(opts, optPlace)
		q.ProjectID = optString(opts, optProject)
		q.TaxonID = optInt(opts, optTaxon)
		if q.PlaceID == 0 && q.ProjectID == "" {
			return "", userErr("Give a place, a project, or both.")
		}
	}
	if v, ok := src.(source.Validator); ok {
		canon, err := v.Validate(ctx, q)
		if err != nil {
			if errors.Is(err, source.ErrInvalidQuery) {
				return "", userError{err.Error()}
			}
			return "", fmt.Errorf("validate %s %s: %w", typ, q, err)
		}
		q = canon
	}
	if typ == model.SourceEBirdNotable {
		ignore.List = b.Ignore.DefaultFor(q.Region)
		if l := optString(opts, optIgnoreList); l != "" {
			if !b.Ignore.Has(l) {
				return "", userErr("Unknown ignore list %q.", l)
			}
			ignore.List = l
		}
	}

	// Keep extra/unignore entries when re-subscribing with the same identity.
	if existing, err := b.Subs.FindByIdentity(ctx, i.ChannelID, typ, q); err != nil {
		return "", err
	} else if existing != nil {
		ignore.Extra = existing.Ignore.Extra
		ignore.Unignore = existing.Ignore.Unignore
		if typ != model.SourceEBirdNotable || optString(opts, optIgnoreList) == "" {
			ignore.List = existing.Ignore.List
		}
	}

	res, err := b.Subs.Upsert(ctx, subs.UpsertRequest{
		GuildID: i.GuildID, ChannelID: i.ChannelID, SourceType: typ, Query: q, Ignore: ignore,
		CreatedBy: userID(i), EnforceCap: true,
	})
	if errors.Is(err, subs.ErrCapReached) {
		return "", userErr("This server has reached its subscription limit. Remove one with /unsubscribe first.")
	}
	if err != nil {
		return "", err
	}

	what := fmt.Sprintf("%s for **%s** in <#%s>", sourceNames[typ], q.String(), i.ChannelID)
	if typ == model.SourceEBirdNotable {
		what += fmt.Sprintf(" (ignore list: %s)", res.Sub.Ignore.List)
	}
	switch {
	case res.Created || res.Resumed:
		verb := "Subscribed to"
		if res.Resumed {
			verb = "Resumed"
		}
		note := "Current results were recorded, so only new ones will be posted."
		if err := b.Engine.Baseline(ctx, res.Sub.ID); err != nil {
			b.log().Warn("immediate baseline failed; the poll loop will retry", "sub", res.Sub.ID, "err", err)
			note = "Current results will be recorded on the next poll, so only new ones will be posted."
		}
		return fmt.Sprintf("%s %s.\n%s\nID: `%s`", verb, what, note, res.Sub.ID), nil
	case res.Modified:
		return fmt.Sprintf("Updated %s.\nID: `%s`", what, res.Sub.ID), nil
	default:
		return fmt.Sprintf("This channel is already subscribed to %s.\nID: `%s`", what, res.Sub.ID), nil
	}
}

func describePerms(p int64) string {
	var names []string
	if p&discordgo.PermissionViewChannel != 0 {
		names = append(names, "View Channel")
	}
	if p&discordgo.PermissionSendMessages != 0 {
		names = append(names, "Send Messages")
	}
	if p&discordgo.PermissionEmbedLinks != 0 {
		names = append(names, "Embed Links")
	}
	return strings.Join(names, ", ")
}

func (b *Bot) lookupSub(ctx context.Context, i *discordgo.Interaction, id string) (*model.Subscription, error) {
	if id == "" {
		return nil, userErr("Pick a subscription from the list.")
	}
	s, err := b.Subs.GetInGuild(ctx, i.GuildID, id)
	if errors.Is(err, subs.ErrNotFound) {
		return nil, userErr("No subscription with that ID in this server. Use /list to see them.")
	}
	return s, err
}

func (b *Bot) cmdUnsubscribe(ctx context.Context, i *discordgo.Interaction, data discordgo.ApplicationCommandInteractionData) (string, error) {
	_, opts := subcommand(data)
	s, err := b.lookupSub(ctx, i, optString(opts, optID))
	if err != nil {
		return "", err
	}
	if err := b.Subs.Delete(ctx, s.ID); err != nil {
		return "", err
	}
	return fmt.Sprintf("Removed %s for **%s** in <#%s>.", sourceNames[s.SourceType], s.Query.String(), s.ChannelID), nil
}

func health(s *model.Subscription) string {
	switch {
	case s.Status == model.StatusPaused:
		h := "⏸️ paused"
		if s.PauseReason != "" {
			h += ": " + s.PauseReason
		}
		if s.PausedAt != nil {
			h += fmt.Sprintf(" (<t:%d:R>)", s.PausedAt.Unix())
		}
		if s.PauseReason != model.PauseRemoved {
			h += " — run /subscribe again to resume"
		}
		return h
	case s.ConsecutiveFailures > 0:
		h := fmt.Sprintf("⚠️ failing (%d polls)", s.ConsecutiveFailures)
		if s.LastError != "" {
			h += ": " + s.LastError
		}
		return h
	case s.BaselinedAt == nil:
		return "⏳ starting"
	case s.LastSuccessAt != nil:
		return fmt.Sprintf("✅ active, last checked <t:%d:R>", s.LastSuccessAt.Unix())
	default:
		return "✅ active"
	}
}

func (b *Bot) cmdList(ctx context.Context, i *discordgo.Interaction) (string, error) {
	list, err := b.Subs.ListGuild(ctx, i.GuildID)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "No subscriptions yet. Use /subscribe in the channel where you want posts.", nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "**%d subscription(s)**\n", len(list))
	for _, s := range list {
		fmt.Fprintf(&sb, "• <#%s> %s **%s** — %s · `%s`\n", s.ChannelID, sourceNames[s.SourceType], s.Query.String(), health(s), s.ID)
	}
	return sb.String(), nil
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(ignorelist.Normalize(x), ignorelist.Normalize(v)) {
			return true
		}
	}
	return false
}

func removeFold(list []string, v string) []string {
	var out []string
	for _, x := range list {
		if !strings.EqualFold(ignorelist.Normalize(x), ignorelist.Normalize(v)) {
			out = append(out, x)
		}
	}
	return out
}

var speciesPattern = regexp.MustCompile(`^[\p{L}\p{N} '’.,()/\-×]+$`)

func (b *Bot) cmdIgnore(ctx context.Context, i *discordgo.Interaction, data discordgo.ApplicationCommandInteractionData) (string, error) {
	action, opts := subcommand(data)
	s, err := b.lookupSub(ctx, i, optString(opts, optSubscription))
	if err != nil {
		return "", err
	}
	species := optString(opts, optSpecies)
	if action != "show" {
		if species == "" || len(species) > 100 || !speciesPattern.MatchString(species) {
			return "", userErr("Give a common name (e.g. Snow Goose), an eBird species code, or an iNat taxon ID.")
		}
	}
	switch action {
	case "add":
		s, err = b.Subs.SetIgnore(ctx, s.ID, func(ig *model.IgnoreSettings) {
			ig.Unignore = removeFold(ig.Unignore, species)
			if !containsFold(ig.Extra, species) {
				ig.Extra = append(ig.Extra, species)
			}
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("**%s** will be skipped for %s **%s**.", species, sourceNames[s.SourceType], s.Query.String()), nil
	case "remove":
		onList := b.Ignore.Ignored(model.IgnoreSettings{List: s.Ignore.List}, model.Observation{CommonName: species, SpeciesCode: species})
		s, err = b.Subs.SetIgnore(ctx, s.ID, func(ig *model.IgnoreSettings) {
			ig.Extra = removeFold(ig.Extra, species)
			if onList && !containsFold(ig.Unignore, species) {
				ig.Unignore = append(ig.Unignore, species)
			}
		})
		if err != nil {
			return "", err
		}
		msg := fmt.Sprintf("**%s** will be posted for %s **%s**.", species, sourceNames[s.SourceType], s.Query.String())
		if onList {
			msg += fmt.Sprintf(" (It's on the %s list, so it was added as an exception.)", s.Ignore.List)
		}
		return msg, nil
	case "show":
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s **%s** in <#%s>\n", sourceNames[s.SourceType], s.Query.String(), s.ChannelID)
		fmt.Fprintf(&sb, "Ignore list: **%s**", s.Ignore.List)
		if s.Ignore.List != ignorelist.None && s.Ignore.List != "" {
			fmt.Fprintf(&sb, " (%d species; see lists/ebird/%s.txt in the repository)", len(b.Ignore.Entries(s.Ignore.List)), s.Ignore.List)
		}
		sb.WriteString("\n")
		fmt.Fprintf(&sb, "Also skipped: %s\n", joinOrNone(s.Ignore.Extra))
		fmt.Fprintf(&sb, "Posted despite the list: %s\n", joinOrNone(s.Ignore.Unignore))
		return sb.String(), nil
	}
	return "", userErr("Unknown action.")
}

func joinOrNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

// --- admin ---

var snowflake = regexp.MustCompile(`^\d{15,22}$`)

func (b *Bot) cmdAdmin(ctx context.Context, i *discordgo.Interaction, data discordgo.ApplicationCommandInteractionData) (string, error) {
	if b.HomeGuildID == "" || i.GuildID != b.HomeGuildID || !b.TeamMembers[userID(i)] {
		return "", userErr("Only members of the bot's team can use /admin.")
	}
	action, opts := subcommand(data)
	guild := optString(opts, optGuild)
	if guild != "" && !snowflake.MatchString(guild) {
		return "", userErr("%q isn't a server ID.", guild)
	}
	switch action {
	case "allow":
		newly, ids, err := b.Subs.AllowGuild(ctx, guild, userID(i), int(optInt(opts, optCap)))
		if err != nil {
			return "", err
		}
		if !newly {
			return fmt.Sprintf("Server `%s` was already enabled; settings updated.", guild), nil
		}
		failed := 0
		for _, id := range ids {
			if err := b.Engine.Baseline(ctx, id); err != nil {
				failed++
				b.log().Warn("baseline after allow failed; the poll loop will retry", "sub", id, "err", err)
			}
		}
		msg := fmt.Sprintf("Enabled server `%s`. %d existing subscription(s) baselined.", guild, len(ids)-failed)
		if failed > 0 {
			msg += fmt.Sprintf(" %d will be baselined on the next poll.", failed)
		}
		return msg, nil
	case "revoke":
		if err := b.Subs.RevokeGuild(ctx, guild); err != nil {
			return "", err
		}
		return fmt.Sprintf("Disabled server `%s`. Its subscriptions are kept but won't be polled.", guild), nil
	case "list":
		guilds, err := b.Subs.ListGuilds(ctx)
		if err != nil {
			return "", err
		}
		all, err := b.Subs.List(ctx)
		if err != nil {
			return "", err
		}
		counts := map[string]int{}
		for _, s := range all {
			counts[s.GuildID]++
		}
		if len(guilds) == 0 {
			return "No servers enabled.", nil
		}
		var sb strings.Builder
		for _, g := range guilds {
			capNote := ""
			if g.SubscriptionCap > 0 {
				capNote = fmt.Sprintf(", cap %d", g.SubscriptionCap)
			}
			fmt.Fprintf(&sb, "• `%s` — %d subscription(s)%s, enabled <t:%d:R> by <@%s>\n", g.ID, counts[g.ID], capNote, g.AllowedAt.Unix(), g.AllowedBy)
		}
		return sb.String(), nil
	case "status":
		return b.adminStatus(ctx, guild)
	}
	return "", userErr("Unknown action.")
}

func (b *Bot) adminStatus(ctx context.Context, guild string) (string, error) {
	all, err := b.Subs.List(ctx)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	byGuild := map[string]int{}
	for _, s := range all {
		if guild != "" && s.GuildID != guild {
			continue
		}
		byGuild[s.GuildID]++
		allowed, err := b.Subs.IsAllowed(ctx, s.GuildID)
		if err != nil {
			return "", err
		}
		flags := ""
		if !allowed {
			flags += " 🚫 server not enabled"
		}
		if b.BotPerms != nil {
			perms, err := b.BotPerms(s.ChannelID)
			switch {
			case err != nil:
				flags += " ❓ channel not visible to the bot"
			case RequiredChannelPerms&^perms != 0:
				flags += " ❗ missing " + describePerms(RequiredChannelPerms&^perms)
			}
		}
		fmt.Fprintf(&sb, "• `%s` <#%s> %s %s — %s%s\n", s.GuildID, s.ChannelID, s.SourceType, s.Query.String(), health(s), flags)
	}
	if sb.Len() == 0 {
		return "No subscriptions.", nil
	}
	header := fmt.Sprintf("**%d subscription(s) across %d server(s)**\n", func() int {
		n := 0
		for _, c := range byGuild {
			n += c
		}
		return n
	}(), len(sortedKeys(byGuild)))
	return header + sb.String(), nil
}

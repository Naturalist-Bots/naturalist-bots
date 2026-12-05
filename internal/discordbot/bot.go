// Package discordbot handles the Discord gateway side: slash commands, autocomplete,
// access control and guild membership events.
package discordbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

// API is the subset of *discordgo.Session used to answer interactions.
type API interface {
	InteractionRespond(i *discordgo.Interaction, r *discordgo.InteractionResponse, options ...discordgo.RequestOption) error
	InteractionResponseEdit(i *discordgo.Interaction, e *discordgo.WebhookEdit, options ...discordgo.RequestOption) (*discordgo.Message, error)
}

// Baseliner baselines a subscription immediately.
type Baseliner interface {
	Baseline(ctx context.Context, subID string) error
}

// RequiredChannelPerms are what the bot needs in a channel to post embeds.
const RequiredChannelPerms = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks

// Bot answers interactions and reacts to guild events.
type Bot struct {
	API     API
	Subs    *subs.Service
	Engine  Baseliner
	Sources source.Registry
	Ignore  *ignorelist.Registry
	Log     *slog.Logger

	HomeGuildID      string
	RequestAccessURL string
	// TeamMembers may use /admin (user IDs from the application's owning team).
	TeamMembers map[string]bool

	// BotPerms returns the bot's permissions in a channel from gateway state (for /admin status).
	BotPerms func(channelID string) (int64, error)
	// ChannelName returns a channel's name from gateway state, or "".
	ChannelName func(channelID string) string

	// CommandTimeout bounds work after deferring (Discord allows 15 minutes).
	CommandTimeout time.Duration
}

func (b *Bot) log() *slog.Logger {
	if b.Log == nil {
		return slog.Default()
	}
	return b.Log
}

// HandleInteraction dispatches an interaction. It never panics.
func (b *Bot) HandleInteraction(i *discordgo.Interaction) {
	defer func() {
		if r := recover(); r != nil {
			b.log().Error("panic handling interaction", "panic", r, "stack", string(debug.Stack()))
			if i.Type == discordgo.InteractionApplicationCommand {
				b.edit(i, "Something went wrong. The error has been logged.")
			}
		}
	}()
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		b.handleCommand(i)
	case discordgo.InteractionApplicationCommandAutocomplete:
		b.handleAutocomplete(i)
	default:
		// Ignore pings, components and modals.
	}
}

func (b *Bot) defer_(i *discordgo.Interaction) error {
	return b.API.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral},
	})
}

func (b *Bot) edit(i *discordgo.Interaction, content string) {
	if len(content) > 2000 {
		content = content[:1990] + "\n…"
	}
	if _, err := b.API.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &content}); err != nil {
		b.log().Warn("edit interaction response", "err", err)
	}
}

func userID(i *discordgo.Interaction) string {
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

func (b *Bot) handleCommand(i *discordgo.Interaction) {
	// Defer first so slow eBird/iNat calls can't miss Discord's 3-second deadline.
	if err := b.defer_(i); err != nil {
		b.log().Warn("defer interaction", "err", err)
		return
	}
	timeout := b.CommandTimeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	data := i.ApplicationCommandData()
	msg, err := b.runCommand(ctx, i, data)
	if err != nil {
		var ue userError
		if errors.As(err, &ue) {
			msg = ue.msg
		} else {
			b.log().Error("command failed", "command", data.Name, "guild", i.GuildID, "err", err)
			msg = "Something went wrong. The error has been logged; please try again later."
		}
	}
	b.edit(i, msg)
}

// userError is shown to the user verbatim.
type userError struct{ msg string }

func (e userError) Error() string { return e.msg }

func userErr(format string, args ...any) error { return userError{fmt.Sprintf(format, args...)} }

func (b *Bot) runCommand(ctx context.Context, i *discordgo.Interaction, data discordgo.ApplicationCommandInteractionData) (string, error) {
	if i.GuildID == "" {
		return "", userErr("This bot only works in servers.")
	}
	if owner := i.AuthorizingIntegrationOwners[discordgo.ApplicationIntegrationGuildInstall]; owner != i.GuildID {
		return "", userErr("This bot must be installed in this server to use it here.")
	}
	if data.Name == cmdAdmin {
		return b.cmdAdmin(ctx, i, data)
	}
	if i.Member == nil || i.Member.Permissions&discordgo.PermissionManageChannels == 0 {
		return "", userErr("You need the Manage Channels permission to use this command.")
	}
	allowed, err := b.Subs.IsAllowed(ctx, i.GuildID)
	if err != nil {
		return "", err
	}
	if !allowed {
		msg := "This server isn't enabled yet."
		if b.RequestAccessURL != "" {
			msg += " Request access at " + b.RequestAccessURL
		}
		return "", userError{msg}
	}
	switch data.Name {
	case cmdSubscribe:
		return b.cmdSubscribe(ctx, i, data)
	case cmdUnsubscribe:
		return b.cmdUnsubscribe(ctx, i, data)
	case cmdList:
		return b.cmdList(ctx, i)
	case cmdIgnore:
		return b.cmdIgnore(ctx, i, data)
	}
	return "", userErr("Unknown command.")
}

// options flattens a (sub)command's options by name.
func options(opts []*discordgo.ApplicationCommandInteractionDataOption) map[string]*discordgo.ApplicationCommandInteractionDataOption {
	m := map[string]*discordgo.ApplicationCommandInteractionDataOption{}
	for _, o := range opts {
		m[o.Name] = o
	}
	return m
}

func optString(m map[string]*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	if o, ok := m[name]; ok {
		if s, ok := o.Value.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func optInt(m map[string]*discordgo.ApplicationCommandInteractionDataOption, name string) int64 {
	if o, ok := m[name]; ok {
		switch v := o.Value.(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		}
	}
	return 0
}

// sub returns the single subcommand option, if any.
func subcommand(data discordgo.ApplicationCommandInteractionData) (string, map[string]*discordgo.ApplicationCommandInteractionDataOption) {
	if len(data.Options) == 1 && data.Options[0].Type == discordgo.ApplicationCommandOptionSubCommand {
		return data.Options[0].Name, options(data.Options[0].Options)
	}
	return "", options(data.Options)
}

// --- autocomplete ---

func (b *Bot) handleAutocomplete(i *discordgo.Interaction) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	choices := b.autocompleteChoices(ctx, i)
	if err := b.API.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{Choices: choices},
	}); err != nil {
		b.log().Warn("autocomplete respond", "err", err)
	}
}

func focused(opts []*discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	for _, o := range opts {
		if o.Focused {
			return o
		}
		if f := focused(o.Options); f != nil {
			return f
		}
	}
	return nil
}

func (b *Bot) autocompleteChoices(ctx context.Context, i *discordgo.Interaction) []*discordgo.ApplicationCommandOptionChoice {
	choices := []*discordgo.ApplicationCommandOptionChoice{}
	if i.GuildID == "" {
		return choices
	}
	f := focused(i.ApplicationCommandData().Options)
	if f == nil || (f.Name != optID && f.Name != optSubscription) {
		return choices
	}
	typed, _ := f.Value.(string)
	typed = strings.ToLower(strings.TrimSpace(typed))
	list, err := b.Subs.ListGuild(ctx, i.GuildID) // scoped to the caller's guild
	if err != nil {
		b.log().Warn("autocomplete list", "err", err)
		return choices
	}
	for _, s := range list {
		label := b.subLabel(s)
		if typed != "" && !strings.Contains(strings.ToLower(label), typed) && !strings.HasPrefix(s.ID, typed) {
			continue
		}
		if len(label) > 100 {
			label = label[:99] + "…"
		}
		choices = append(choices, &discordgo.ApplicationCommandOptionChoice{Name: label, Value: s.ID})
		if len(choices) == 25 {
			break
		}
	}
	return choices
}

func (b *Bot) channelLabel(id string) string {
	if b.ChannelName != nil {
		if n := b.ChannelName(id); n != "" {
			return "#" + n
		}
	}
	return "<#" + id + ">"
}

func (b *Bot) subLabel(s *model.Subscription) string {
	status := ""
	if s.Status == model.StatusPaused {
		status = " (paused)"
	}
	return fmt.Sprintf("%s %s %s%s · %s", b.channelLabel(s.ChannelID), s.SourceType, s.Query.String(), status, shortID(s.ID))
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

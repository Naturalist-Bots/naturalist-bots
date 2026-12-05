package discordbot

import (
	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
)

// Command and option names.
const (
	cmdSubscribe   = "subscribe"
	cmdUnsubscribe = "unsubscribe"
	cmdList        = "list"
	cmdIgnore      = "ignore"
	cmdAdmin       = "admin"

	optRegion       = "region"
	optIgnoreList   = "ignore-list"
	optLocation     = "location"
	optPlace        = "place"
	optProject      = "project"
	optTaxon        = "taxon"
	optID           = "id"
	optSubscription = "subscription"
	optSpecies      = "species"
	optGuild        = "guild"
	optCap          = "cap"
)

func ptr[T any](v T) *T { return &v }

var (
	guildInstallOnly = &[]discordgo.ApplicationIntegrationType{discordgo.ApplicationIntegrationGuildInstall}
	guildContextOnly = &[]discordgo.InteractionContextType{discordgo.InteractionContextGuild}
	manageChannels   = ptr(int64(discordgo.PermissionManageChannels))
)

// GlobalCommands returns the commands registered for every guild.
func GlobalCommands(lists *ignorelist.Registry, sourceTypes map[string]bool) []*discordgo.ApplicationCommand {
	var listChoices []*discordgo.ApplicationCommandOptionChoice
	for _, n := range lists.Names() {
		listChoices = append(listChoices, &discordgo.ApplicationCommandOptionChoice{Name: n, Value: n})
	}
	listChoices = append(listChoices, &discordgo.ApplicationCommandOptionChoice{Name: "none (post every notable sighting)", Value: ignorelist.None})
	if len(listChoices) > 25 {
		listChoices = listChoices[:25]
	}

	var subcommands []*discordgo.ApplicationCommandOption
	if sourceTypes[model.SourceEBirdNotable] {
		subcommands = append(subcommands, &discordgo.ApplicationCommandOption{
			Name:        model.SourceEBirdNotable,
			Description: "Post eBird notable (rare) sightings for a region in this channel",
			Type:        discordgo.ApplicationCommandOptionSubCommand,
			Options: []*discordgo.ApplicationCommandOption{
				{Name: optRegion, Description: "eBird region or hotspot: US-IL, US-IL-031 (a county), or L123456", Type: discordgo.ApplicationCommandOptionString, Required: true, MaxLength: 20},
				{Name: optIgnoreList, Description: "Species list to skip (default: your state's list, if there is one)", Type: discordgo.ApplicationCommandOptionString, Choices: listChoices},
			},
		})
	}
	if sourceTypes[model.SourceEBirdChecklists] {
		subcommands = append(subcommands, &discordgo.ApplicationCommandOption{
			Name:        model.SourceEBirdChecklists,
			Description: "Post every new eBird checklist for a county or hotspot in this channel",
			Type:        discordgo.ApplicationCommandOptionSubCommand,
			Options: []*discordgo.ApplicationCommandOption{
				{Name: optLocation, Description: "County (US-IL-031) or hotspot (L123456)", Type: discordgo.ApplicationCommandOptionString, Required: true, MaxLength: 20},
			},
		})
	}
	if sourceTypes[model.SourceINat] {
		subcommands = append(subcommands, &discordgo.ApplicationCommandOption{
			Name:        model.SourceINat,
			Description: "Post new iNaturalist observations for a place or project in this channel",
			Type:        discordgo.ApplicationCommandOptionSubCommand,
			Options: []*discordgo.ApplicationCommandOption{
				{Name: optPlace, Description: "iNaturalist place ID (the number in inaturalist.org/places/…)", Type: discordgo.ApplicationCommandOptionInteger, MinValue: ptr(1.0)},
				{Name: optProject, Description: "iNaturalist project slug or ID", Type: discordgo.ApplicationCommandOptionString, MaxLength: 100},
				{Name: optTaxon, Description: "Only this taxon ID and its descendants (required for large places)", Type: discordgo.ApplicationCommandOptionInteger, MinValue: ptr(1.0)},
			},
		})
	}

	subOpt := func(name string) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Name: name, Description: "Subscription (start typing to search)", Type: discordgo.ApplicationCommandOptionString, Required: true, Autocomplete: true}
	}

	cmds := []*discordgo.ApplicationCommand{
		{
			Name:        cmdSubscribe,
			Description: "Subscribe this channel to a feed of observations",
			Options:     subcommands,
		},
		{
			Name:        cmdUnsubscribe,
			Description: "Remove a subscription",
			Options:     []*discordgo.ApplicationCommandOption{subOpt(optID)},
		},
		{
			Name:        cmdList,
			Description: "List this server's subscriptions and their health",
		},
		{
			Name:        cmdIgnore,
			Description: "Change which species a subscription skips",
			Options: []*discordgo.ApplicationCommandOption{
				{Name: "add", Description: "Skip a species", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{
					subOpt(optSubscription),
					{Name: optSpecies, Description: "Common name or eBird species code (iNat: taxon ID)", Type: discordgo.ApplicationCommandOptionString, Required: true, MaxLength: 100},
				}},
				{Name: "remove", Description: "Stop skipping a species (including one on the regional list)", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{
					subOpt(optSubscription),
					{Name: optSpecies, Description: "Common name or eBird species code (iNat: taxon ID)", Type: discordgo.ApplicationCommandOptionString, Required: true, MaxLength: 100},
				}},
				{Name: "show", Description: "Show a subscription's ignore settings", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{
					subOpt(optSubscription),
				}},
			},
		},
	}
	for _, c := range cmds {
		c.DefaultMemberPermissions = manageChannels
		c.IntegrationTypes = guildInstallOnly
		c.Contexts = guildContextOnly
	}
	return cmds
}

// AdminCommands returns the commands registered only in the home guild.
func AdminCommands() []*discordgo.ApplicationCommand {
	guildOpt := func(required bool) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Name: optGuild, Description: "Server ID", Type: discordgo.ApplicationCommandOptionString, Required: required, MaxLength: 25}
	}
	return []*discordgo.ApplicationCommand{{
		Name:             cmdAdmin,
		Description:      "Manage which servers can use the bot (team members only)",
		IntegrationTypes: guildInstallOnly,
		Contexts:         guildContextOnly,
		Options: []*discordgo.ApplicationCommandOption{
			{Name: "allow", Description: "Enable a server", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{
				guildOpt(true),
				{Name: optCap, Description: "Subscription limit for this server (default from config)", Type: discordgo.ApplicationCommandOptionInteger, MinValue: ptr(1.0), MaxValue: 500},
			}},
			{Name: "revoke", Description: "Disable a server (its subscriptions are kept but not polled)", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{guildOpt(true)}},
			{Name: "list", Description: "List enabled servers", Type: discordgo.ApplicationCommandOptionSubCommand},
			{Name: "status", Description: "Subscription health and channel permissions", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandOption{guildOpt(false)}},
		},
	}}
}

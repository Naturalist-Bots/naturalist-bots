package discordbot

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store/memory"
	"github.com/Naturalist-Bots/naturalist-bots/internal/subs"
)

// --- fakes ---

type fakeAPI struct {
	mu        sync.Mutex
	responses []*discordgo.InteractionResponse
	respondAt []time.Time
	edits     []string
}

func (f *fakeAPI) InteractionRespond(_ *discordgo.Interaction, r *discordgo.InteractionResponse, _ ...discordgo.RequestOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, r)
	f.respondAt = append(f.respondAt, time.Now())
	return nil
}

func (f *fakeAPI) InteractionResponseEdit(_ *discordgo.Interaction, e *discordgo.WebhookEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, *e.Content)
	return &discordgo.Message{}, nil
}

func (f *fakeAPI) lastEdit() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.edits) == 0 {
		return ""
	}
	return f.edits[len(f.edits)-1]
}

type fakeBaseliner struct {
	mu  sync.Mutex
	ids []string
	err error
}

func (f *fakeBaseliner) Baseline(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	return f.err
}

type fakeSource struct {
	typ   string
	delay time.Duration
}

func (f fakeSource) Type() string { return f.typ }
func (f fakeSource) Fetch(context.Context, model.Query, int64) (source.Result, error) {
	return source.Result{}, nil
}
func (f fakeSource) Format(model.Observation) sink.Message { return sink.Message{} }
func (f fakeSource) Summary([]string, int) sink.Message    { return sink.Message{} }
func (f fakeSource) Validate(ctx context.Context, q model.Query) (model.Query, error) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if q.Region == "BAD" {
		return q, source.InvalidQuery("eBird doesn't recognise BAD")
	}
	if f.typ == model.SourceEBirdChecklists && strings.Count(q.Region, "-") < 2 && !strings.HasPrefix(q.Region, "L") {
		return q, source.InvalidQuery("Checklist feeds need a county or hotspot")
	}
	if f.typ == model.SourceINat && q.PlaceID == 1 && q.TaxonID == 0 {
		return q, source.InvalidQuery("too many observations; add a taxon")
	}
	q.Region = strings.ToUpper(q.Region)
	return q, nil
}

const (
	guildA  = "100000000000000001"
	guildB  = "100000000000000002"
	home    = "100000000000000009"
	admin   = "200000000000000001"
	member  = "200000000000000002"
	channel = "300000000000000001"
)

type harness struct {
	t    *testing.T
	api  *fakeAPI
	subs *subs.Service
	base *fakeBaseliner
	bot  *Bot
}

func newHarness(t *testing.T) *harness {
	reg := mustLists(t)
	h := &harness{t: t, api: &fakeAPI{}, subs: subs.New(memory.New()), base: &fakeBaseliner{}}
	h.bot = &Bot{
		API: h.api, Subs: h.subs, Engine: h.base, Ignore: reg,
		Sources: source.Registry{
			model.SourceEBirdNotable:    fakeSource{typ: model.SourceEBirdNotable},
			model.SourceEBirdChecklists: fakeSource{typ: model.SourceEBirdChecklists},
			model.SourceINat:            fakeSource{typ: model.SourceINat},
		},
		HomeGuildID:      home,
		RequestAccessURL: "https://example.test/request",
		TeamMembers:      map[string]bool{admin: true},
	}
	return h
}

func mustLists(t *testing.T) *ignorelist.Registry {
	r, err := ignorelist.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func opt(name string, v any) *discordgo.ApplicationCommandInteractionDataOption {
	o := &discordgo.ApplicationCommandInteractionDataOption{Name: name, Value: v}
	switch v.(type) {
	case string:
		o.Type = discordgo.ApplicationCommandOptionString
	case float64:
		o.Type = discordgo.ApplicationCommandOptionInteger
	}
	return o
}

func sub(name string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionSubCommand, Options: opts}
}

type ixOpt func(i *discordgo.Interaction)

func inGuild(g string) ixOpt {
	return func(i *discordgo.Interaction) {
		i.GuildID = g
		i.AuthorizingIntegrationOwners = map[discordgo.ApplicationIntegrationType]string{0: g}
	}
}
func asUser(u string, perms int64) ixOpt {
	return func(i *discordgo.Interaction) {
		i.Member = &discordgo.Member{User: &discordgo.User{ID: u}, Permissions: perms}
	}
}
func appPerms(p int64) ixOpt { return func(i *discordgo.Interaction) { i.AppPermissions = p } }

func command(name string, opts []*discordgo.ApplicationCommandInteractionDataOption, mods ...ixOpt) *discordgo.Interaction {
	i := &discordgo.Interaction{
		Type:      discordgo.InteractionApplicationCommand,
		ChannelID: channel,
		Data:      discordgo.ApplicationCommandInteractionData{Name: name, Options: opts},
	}
	inGuild(guildA)(i)
	asUser(member, discordgo.PermissionManageChannels)(i)
	appPerms(RequiredChannelPerms)(i)
	for _, m := range mods {
		m(i)
	}
	return i
}

func (h *harness) run(i *discordgo.Interaction) string {
	h.t.Helper()
	h.bot.HandleInteraction(i)
	return h.api.lastEdit()
}

func (h *harness) allow(g string) {
	h.subs.AllowGuild(context.Background(), g, admin, 0)
}

func notable(region string, extra ...*discordgo.ApplicationCommandInteractionDataOption) []*discordgo.ApplicationCommandInteractionDataOption {
	return []*discordgo.ApplicationCommandInteractionDataOption{sub(model.SourceEBirdNotable, append([]*discordgo.ApplicationCommandInteractionDataOption{opt(optRegion, region)}, extra...)...)}
}

func contains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("%q does not contain %q", got, want)
	}
}

// --- tests ---

func TestDefersBeforeSlowValidation(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.bot.Sources[model.SourceEBirdNotable] = fakeSource{typ: model.SourceEBirdNotable, delay: 300 * time.Millisecond}
	start := time.Now()
	out := h.run(command(cmdSubscribe, notable("US-IL")))
	if len(h.api.responses) != 1 || h.api.responses[0].Type != discordgo.InteractionResponseDeferredChannelMessageWithSource {
		t.Fatalf("expected a deferred response: %+v", h.api.responses)
	}
	if h.api.responses[0].Data.Flags != discordgo.MessageFlagsEphemeral {
		t.Fatal("deferred response should be ephemeral")
	}
	if h.api.respondAt[0].Sub(start) > 100*time.Millisecond {
		t.Fatalf("deferred too late: %v", h.api.respondAt[0].Sub(start))
	}
	contains(t, out, "Subscribed to eBird notable sightings")
}

func TestNotAllowlistedGetsRequestAccess(t *testing.T) {
	h := newHarness(t)
	out := h.run(command(cmdSubscribe, notable("US-IL")))
	contains(t, out, "isn't enabled yet")
	contains(t, out, "https://example.test/request")
	if all, _ := h.subs.List(context.Background()); len(all) != 0 {
		t.Fatal("must not create a subscription")
	}
}

func TestSubscribeCreatesAndBaselines(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	out := h.run(command(cmdSubscribe, notable("us-il-031")))
	contains(t, out, "US-IL-031")
	contains(t, out, "ignore list: us-il")
	all, _ := h.subs.List(context.Background())
	if len(all) != 1 || all[0].Query.Region != "US-IL-031" || all[0].CreatedBy != member {
		t.Fatalf("%+v", all)
	}
	if len(h.base.ids) != 1 || h.base.ids[0] != all[0].ID {
		t.Fatalf("immediate baseline: %v", h.base.ids)
	}
	// Same identity again → no duplicate.
	out = h.run(command(cmdSubscribe, notable("US-IL-031")))
	contains(t, out, "already subscribed")
	if all, _ := h.subs.List(context.Background()); len(all) != 1 {
		t.Fatal("duplicate created")
	}
	// Change the ignore list → update.
	out = h.run(command(cmdSubscribe, notable("US-IL-031", opt(optIgnoreList, "none"))))
	contains(t, out, "Updated")
}

func TestSubscribeUnpauses(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.run(command(cmdSubscribe, notable("US-IL")))
	all, _ := h.subs.List(context.Background())
	h.subs.Pause(context.Background(), all[0].ID, model.PauseSendFailures)
	out := h.run(command(cmdSubscribe, notable("US-IL")))
	contains(t, out, "Resumed")
	s, _ := h.subs.Get(context.Background(), all[0].ID)
	if s.Status != model.StatusActive || len(h.base.ids) != 2 {
		t.Fatalf("%+v %v", s, h.base.ids)
	}
}

func TestSubscribeValidation(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	contains(t, h.run(command(cmdSubscribe, notable("BAD"))), "doesn't recognise")
	checklists := []*discordgo.ApplicationCommandInteractionDataOption{sub(model.SourceEBirdChecklists, opt(optLocation, "US-IL"))}
	contains(t, h.run(command(cmdSubscribe, checklists)), "county or hotspot")
	inatNone := []*discordgo.ApplicationCommandInteractionDataOption{sub(model.SourceINat)}
	contains(t, h.run(command(cmdSubscribe, inatNone)), "place, a project")
	inatBig := []*discordgo.ApplicationCommandInteractionDataOption{sub(model.SourceINat, opt(optPlace, 1.0))}
	contains(t, h.run(command(cmdSubscribe, inatBig)), "add a taxon")
	inatOK := []*discordgo.ApplicationCommandInteractionDataOption{sub(model.SourceINat, opt(optPlace, 1.0), opt(optTaxon, 3.0))}
	contains(t, h.run(command(cmdSubscribe, inatOK)), "Subscribed")
	all, _ := h.subs.List(context.Background())
	if len(all) != 1 || all[0].Query.PlaceID != 1 || all[0].Query.TaxonID != 3 {
		t.Fatalf("%+v", all)
	}
}

func TestSubscribeMissingPermissions(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	out := h.run(command(cmdSubscribe, notable("US-IL"), appPerms(discordgo.PermissionViewChannel)))
	contains(t, out, "Send Messages, Embed Links")
	if all, _ := h.subs.List(context.Background()); len(all) != 0 {
		t.Fatal("must not subscribe")
	}
}

func TestCap(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.subs.GuildCap = 1
	h.run(command(cmdSubscribe, notable("US-IL")))
	contains(t, h.run(command(cmdSubscribe, notable("US-MO"))), "subscription limit")
}

func TestPermissionAndContextChecks(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	contains(t, h.run(command(cmdList, nil, asUser(member, 0))), "Manage Channels")
	dm := command(cmdList, nil)
	dm.GuildID = ""
	contains(t, h.run(dm), "only works in servers")
	userInstall := command(cmdList, nil)
	userInstall.AuthorizingIntegrationOwners = map[discordgo.ApplicationIntegrationType]string{1: member}
	contains(t, h.run(userInstall), "must be installed in this server")
}

func TestUnsubscribeScopedToGuild(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.allow(guildB)
	h.run(command(cmdSubscribe, notable("US-IL")))
	all, _ := h.subs.List(context.Background())
	id := all[0].ID

	// Another guild tries to delete it by typing the ID.
	out := h.run(command(cmdUnsubscribe, []*discordgo.ApplicationCommandInteractionDataOption{opt(optID, id)}, inGuild(guildB)))
	contains(t, out, "No subscription with that ID")
	if _, err := h.subs.Get(context.Background(), id); err != nil {
		t.Fatal("deleted across guilds")
	}
	out = h.run(command(cmdUnsubscribe, []*discordgo.ApplicationCommandInteractionDataOption{opt(optID, id)}))
	contains(t, out, "Removed")
}

func TestAutocompleteScopedToGuild(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.allow(guildB)
	h.run(command(cmdSubscribe, notable("US-IL")))
	h.run(command(cmdSubscribe, notable("US-MO"), inGuild(guildB)))
	i := &discordgo.Interaction{
		Type:    discordgo.InteractionApplicationCommandAutocomplete,
		GuildID: guildA,
		Data: discordgo.ApplicationCommandInteractionData{Name: cmdUnsubscribe, Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: optID, Type: discordgo.ApplicationCommandOptionString, Value: "", Focused: true},
		}},
	}
	h.bot.HandleInteraction(i)
	r := h.api.responses[len(h.api.responses)-1]
	if r.Type != discordgo.InteractionApplicationCommandAutocompleteResult {
		t.Fatalf("type %v", r.Type)
	}
	if len(r.Data.Choices) != 1 || !strings.Contains(r.Data.Choices[0].Name, "US-IL") {
		t.Fatalf("choices: %+v", r.Data.Choices)
	}
	// Nested (ignore add subscription:) focus works too, with filtering.
	i.Data = discordgo.ApplicationCommandInteractionData{Name: cmdIgnore, Options: []*discordgo.ApplicationCommandInteractionDataOption{
		sub("add", &discordgo.ApplicationCommandInteractionDataOption{Name: optSubscription, Type: discordgo.ApplicationCommandOptionString, Value: "zzz", Focused: true}),
	}}
	h.bot.HandleInteraction(i)
	if r := h.api.responses[len(h.api.responses)-1]; len(r.Data.Choices) != 0 {
		t.Fatalf("filter: %+v", r.Data.Choices)
	}
}

func TestListAndIgnore(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.run(command(cmdSubscribe, notable("US-IL")))
	all, _ := h.subs.List(context.Background())
	id := all[0].ID
	contains(t, h.run(command(cmdList, nil)), "US-IL")

	ig := func(action string, extra ...*discordgo.ApplicationCommandInteractionDataOption) string {
		return h.run(command(cmdIgnore, []*discordgo.ApplicationCommandInteractionDataOption{
			sub(action, append([]*discordgo.ApplicationCommandInteractionDataOption{opt(optSubscription, id)}, extra...)...),
		}))
	}
	contains(t, ig("add", opt(optSpecies, "Snowy Owl")), "will be skipped")
	ig("add", opt(optSpecies, "snowy owl")) // no duplicate
	// Removing a species that's on the us-il list adds an exception.
	contains(t, ig("remove", opt(optSpecies, "Snow Goose")), "exception")
	out := ig("show")
	contains(t, out, "Also skipped: Snowy Owl\n")
	contains(t, out, "Posted despite the list: Snow Goose")
	contains(t, ig("remove", opt(optSpecies, "Snowy Owl")), "will be posted")
	s, _ := h.subs.Get(context.Background(), id)
	if len(s.Ignore.Extra) != 0 || len(s.Ignore.Unignore) != 1 {
		t.Fatalf("%+v", s.Ignore)
	}
	// Re-subscribing keeps the custom entries.
	h.run(command(cmdSubscribe, notable("US-IL")))
	s, _ = h.subs.Get(context.Background(), id)
	if len(s.Ignore.Unignore) != 1 {
		t.Fatalf("re-subscribe lost ignore settings: %+v", s.Ignore)
	}
	contains(t, ig("add", opt(optSpecies, "<script>")), "common name")
}

func TestAdmin(t *testing.T) {
	h := newHarness(t)
	adminCmd := func(user string, guild string, opts ...*discordgo.ApplicationCommandInteractionDataOption) string {
		return h.run(command(cmdAdmin, opts, inGuild(guild), asUser(user, 0)))
	}
	// Non-team member, and team member outside the home guild, are rejected.
	contains(t, adminCmd(member, home, sub("allow", opt(optGuild, guildA))), "Only members")
	contains(t, adminCmd(admin, guildA, sub("allow", opt(optGuild, guildA))), "Only members")
	contains(t, adminCmd(admin, home, sub("allow", opt(optGuild, "not-an-id"))), "isn't a server ID")

	// A subscription imported before the guild is allowed gets baselined on allow.
	h.subs.Upsert(context.Background(), subs.UpsertRequest{GuildID: guildA, ChannelID: channel, SourceType: model.SourceEBirdNotable, Query: model.Query{Region: "US-IL"}})
	out := adminCmd(admin, home, sub("allow", opt(optGuild, guildA), opt(optCap, 3.0)))
	contains(t, out, "Enabled server")
	contains(t, out, "1 existing subscription(s) baselined")
	if len(h.base.ids) != 1 {
		t.Fatal("allow must baseline")
	}
	g, _ := h.subs.GetGuild(context.Background(), guildA)
	if g == nil || g.SubscriptionCap != 3 || g.AllowedBy != admin {
		t.Fatalf("%+v", g)
	}
	contains(t, adminCmd(admin, home, sub("list")), guildA)

	h.bot.BotPerms = func(string) (int64, error) { return discordgo.PermissionViewChannel, nil }
	contains(t, adminCmd(admin, home, sub("status")), "missing Send Messages, Embed Links")

	contains(t, adminCmd(admin, home, sub("revoke", opt(optGuild, guildA))), "Disabled")
	if ok, _ := h.subs.IsAllowed(context.Background(), guildA); ok {
		t.Fatal("not revoked")
	}
}

func TestGuildEvents(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.allow(guildA)
	h.run(command(cmdSubscribe, notable("US-IL")))
	all, _ := h.subs.List(ctx)
	id := all[0].ID
	get := func() *model.Subscription { s, _ := h.subs.Get(ctx, id); return s }

	h.bot.OnGuildDelete(&discordgo.GuildDelete{Guild: &discordgo.Guild{ID: guildA, Unavailable: true}})
	if get().Status != model.StatusActive {
		t.Fatal("outage must not pause")
	}
	h.bot.OnGuildDelete(&discordgo.GuildDelete{Guild: &discordgo.Guild{ID: guildA}})
	if s := get(); s.Status != model.StatusPaused || s.PauseReason != model.PauseRemoved {
		t.Fatalf("removal must pause: %+v", s)
	}
	before := len(h.base.ids)
	h.bot.OnGuildCreate(&discordgo.GuildCreate{Guild: &discordgo.Guild{ID: guildA}})
	if s := get(); s.Status != model.StatusActive || s.BaselinedAt != nil {
		t.Fatalf("re-invite must resume with a fresh baseline: %+v", s)
	}
	if len(h.base.ids) != before+1 {
		t.Fatal("re-invite must baseline immediately")
	}

	// READY without the guild → paused as removed.
	h.bot.OnReady(&discordgo.Ready{Guilds: []*discordgo.Guild{{ID: guildB}}})
	if s := get(); s.Status != model.StatusPaused || s.PauseReason != model.PauseRemoved {
		t.Fatalf("READY reconciliation: %+v", s)
	}
	// READY with it → unchanged (resume happens on GUILD_CREATE).
	h.bot.OnReady(&discordgo.Ready{Guilds: []*discordgo.Guild{{ID: guildA}}})
	if get().Status != model.StatusPaused {
		t.Fatal("READY must not resume by itself")
	}
}

func TestPanicRecovered(t *testing.T) {
	h := newHarness(t)
	h.allow(guildA)
	h.bot.Subs = nil // force a nil-pointer panic inside the handler
	out := h.run(command(cmdList, nil))
	contains(t, out, "Something went wrong")
}

func TestCommandDefinitions(t *testing.T) {
	cmds := GlobalCommands(mustLists(t), map[string]bool{model.SourceEBirdNotable: true, model.SourceINat: true})
	for _, c := range cmds {
		if c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionManageChannels {
			t.Fatalf("%s: default perms", c.Name)
		}
		if c.IntegrationTypes == nil || len(*c.IntegrationTypes) != 1 || (*c.IntegrationTypes)[0] != discordgo.ApplicationIntegrationGuildInstall {
			t.Fatalf("%s: integration types", c.Name)
		}
		if c.Contexts == nil || (*c.Contexts)[0] != discordgo.InteractionContextGuild {
			t.Fatalf("%s: contexts", c.Name)
		}
	}
	var names []string
	for _, o := range cmds[0].Options {
		names = append(names, o.Name)
	}
	if fmt.Sprint(names) != "[ebird-notable inat]" {
		t.Fatalf("subscribe subcommands follow enabled sources: %v", names)
	}
}

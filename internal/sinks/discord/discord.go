package discord

import (
	"context"

	"github.com/bwmarrin/discordgo"
	"github.com/google/uuid"
	"github.com/samber/lo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/sources"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sources/ebird"
)

const (
	SinkType = "Discord"
)

var (
	CurrentSession *discordgo.Session
)

type DiscordSink struct {
	SinkType  string
	Id        string
	GuildId   string
	ChannelId string

	// Sources is mapped into a sub-collection
	Sources []sources.Source `firestore:"-"`
}

func NewDiscordSink(guildId string, channelId string) *DiscordSink {
	return &DiscordSink{
		SinkType:  SinkType,
		Id:        "discord-" + uuid.NewString()[0:8],
		GuildId:   guildId,
		ChannelId: channelId,
		Sources:   []sources.Source{},
	}
}

func (s *DiscordSink) GetId() string {
	return s.Id
}

func (s *DiscordSink) GetSources() []sources.Source {
	return s.Sources
}

func (s *DiscordSink) AddSource(source sources.Source) {
	s.Sources = append(s.Sources, source)
}

func (s *DiscordSink) DispatchEbirdObservations(ctx context.Context, obs []ebird.EbirdObservation) error {

	for i := range obs {
		ob := &obs[i]

		_, err := CurrentSession.ChannelMessageSendEmbed(s.ChannelId, &discordgo.MessageEmbed{
			Title: ob.Title(),
			Fields: []*discordgo.MessageEmbedField{
				{Name: "Observer", Value: ob.Observer()},
				{Name: "Location", Value: ob.Location()},
				{Name: "Date", Value: ob.DateString()},
				{Name: "Confirmed?", Value: lo.Ternary(ob.IsConfirmed(), "Yes", "No")},
				{Name: "Check it out on eBird", Value: ob.URL().String(), Inline: false},
			},
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// Package discord posts messages to Discord channels as embeds over the REST API.
package discord

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
)

// Discord JSON error codes we classify.
const (
	CodeUnknownChannel     = 10003
	CodeMissingAccess      = 50001
	CodeMissingPermissions = 50013
	CodeInvalidFormBody    = 50035
)

// Sender is the subset of *discordgo.Session the sink needs.
type Sender interface {
	ChannelMessageSendEmbed(channelID string, embed *discordgo.MessageEmbed, options ...discordgo.RequestOption) (*discordgo.Message, error)
}

// Sink posts to Discord. discordgo's REST client applies per-route rate limiting.
type Sink struct {
	S Sender
}

// New returns a sink using s (typically a *discordgo.Session).
func New(s Sender) *Sink { return &Sink{S: s} }

// Embed converts a message to a Discord embed, sanitising it to fit Discord's limits.
func Embed(m sink.Message) *discordgo.MessageEmbed {
	m = sink.Sanitize(m)
	e := &discordgo.MessageEmbed{
		Title:       m.Title,
		URL:         m.URL,
		Description: m.Description,
		Color:       m.Color,
	}
	for _, f := range m.Fields {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: f.Name, Value: f.Value, Inline: f.Inline})
	}
	if m.ImageURL != "" {
		e.Image = &discordgo.MessageEmbedImage{URL: m.ImageURL}
	}
	if m.Footer != "" {
		e.Footer = &discordgo.MessageEmbedFooter{Text: m.Footer}
	}
	return e
}

// Post sends messages in order. After a permanent subscription error the rest are skipped.
func (s *Sink) Post(ctx context.Context, t sink.Target, msgs []sink.Message) []sink.Result {
	res := make([]sink.Result, len(msgs))
	stop := false
	for i, m := range msgs {
		if stop || ctx.Err() != nil {
			res[i] = sink.Result{Outcome: sink.Skipped}
			continue
		}
		_, err := s.S.ChannelMessageSendEmbed(t.ChannelID, Embed(m), discordgo.WithContext(ctx))
		o := Classify(err)
		res[i] = sink.Result{Outcome: o, Err: err}
		if o == sink.PermanentSubscription {
			res[i].Err = &sendError{reason: DescribeError(err), err: err}
			stop = true
		}
	}
	return res
}

// Classify maps a discordgo error to an outcome.
func Classify(err error) sink.Outcome {
	if err == nil {
		return sink.OK
	}
	var re *discordgo.RESTError
	if !errors.As(err, &re) || re.Response == nil {
		return sink.Retryable // network or unknown errors
	}
	code := 0
	if re.Message != nil {
		code = re.Message.Code
	}
	switch code {
	case CodeUnknownChannel, CodeMissingAccess, CodeMissingPermissions:
		return sink.PermanentSubscription
	case CodeInvalidFormBody:
		return sink.PermanentMessage
	}
	switch status := re.Response.StatusCode; {
	case status == http.StatusForbidden, status == http.StatusNotFound:
		return sink.PermanentSubscription
	case status == http.StatusTooManyRequests, status >= 500:
		return sink.Retryable
	case status == http.StatusBadRequest:
		return sink.PermanentMessage
	case status == http.StatusUnauthorized:
		return sink.Retryable // bad token: a deploy problem, not the subscription's fault
	default:
		return sink.Retryable
	}
}

// DescribeError gives a short, user-facing reason for a pause.
func DescribeError(err error) string {
	var re *discordgo.RESTError
	if errors.As(err, &re) && re.Message != nil {
		switch re.Message.Code {
		case CodeMissingAccess:
			return "the bot can't see the channel (Missing Access)"
		case CodeMissingPermissions:
			return "the bot lacks permission to post in the channel"
		case CodeUnknownChannel:
			return "the channel no longer exists"
		}
		return fmt.Sprintf("Discord error %d: %s", re.Message.Code, re.Message.Message)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// sendError carries a readable reason (used as the pause reason) and the underlying error.
type sendError struct {
	reason string
	err    error
}

func (e *sendError) Error() string { return e.reason }
func (e *sendError) Unwrap() error { return e.err }

var _ sink.Sink = (*Sink)(nil)

// Package sink defines where formatted messages go (Discord, or stdout for dry runs).
package sink

import (
	"context"
	"fmt"
)

// Field is a name/value pair in a message.
type Field struct {
	Name   string
	Value  string
	Inline bool
}

// Message is a sink-neutral rich message (maps onto a Discord embed).
type Message struct {
	Title       string
	URL         string
	Description string
	Fields      []Field
	ImageURL    string
	Color       int
	// Footer is optional small print (e.g. attribution).
	Footer string
}

// Target identifies where to post.
type Target struct {
	GuildID   string
	ChannelID string
}

// Outcome classifies the result of posting one message.
type Outcome int

const (
	// OK means the message was delivered.
	OK Outcome = iota
	// Retryable failures (5xx, 429, network): leave the item unseen and try next poll.
	Retryable
	// PermanentSubscription failures (missing access/permissions, unknown channel): pause the subscription.
	PermanentSubscription
	// PermanentMessage failures (invalid body): drop this message and mark it seen.
	PermanentMessage
	// Skipped means the sink didn't attempt the message (after a permanent subscription error).
	Skipped
)

func (o Outcome) String() string {
	switch o {
	case OK:
		return "ok"
	case Retryable:
		return "retryable"
	case PermanentSubscription:
		return "permanent-subscription"
	case PermanentMessage:
		return "permanent-message"
	case Skipped:
		return "skipped"
	}
	return fmt.Sprintf("outcome(%d)", int(o))
}

// Result is the outcome for one message.
type Result struct {
	Outcome Outcome
	Err     error
}

// Sink posts messages.
type Sink interface {
	// Post sends msgs in order and returns one Result per message. After a
	// PermanentSubscription failure the remaining messages are Skipped.
	Post(ctx context.Context, t Target, msgs []Message) []Result
}

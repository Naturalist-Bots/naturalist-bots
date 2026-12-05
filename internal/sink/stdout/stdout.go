// Package stdout is a sink that prints messages, for dry runs.
package stdout

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
)

// Sink writes messages as text.
type Sink struct {
	mu sync.Mutex
	W  io.Writer
}

// New returns a sink writing to w.
func New(w io.Writer) *Sink { return &Sink{W: w} }

// Post prints each message and reports success.
func (s *Sink) Post(_ context.Context, t sink.Target, msgs []sink.Message) []sink.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := make([]sink.Result, len(msgs))
	for _, m := range msgs {
		fmt.Fprint(s.W, Render(t, sink.Sanitize(m)))
	}
	return res
}

// Render formats a message as plain text.
func Render(t sink.Target, m sink.Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "── guild %s / channel %s ──\n", t.GuildID, t.ChannelID)
	fmt.Fprintf(&b, "%s\n", m.Title)
	if m.URL != "" {
		fmt.Fprintf(&b, "  <%s>\n", m.URL)
	}
	if m.Description != "" {
		for _, line := range strings.Split(m.Description, "\n") {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	for _, f := range m.Fields {
		fmt.Fprintf(&b, "  %s: %s\n", f.Name, f.Value)
	}
	if m.ImageURL != "" {
		fmt.Fprintf(&b, "  [image] %s\n", m.ImageURL)
	}
	if m.Footer != "" {
		fmt.Fprintf(&b, "  -- %s\n", m.Footer)
	}
	b.WriteString("\n")
	return b.String()
}

var _ sink.Sink = (*Sink)(nil)

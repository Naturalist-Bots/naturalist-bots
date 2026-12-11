// Package source defines where observations come from.
package source

import (
	"context"
	"errors"

	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
)

// Result is what a fetch returns.
type Result struct {
	// Observations, oldest first.
	Observations []model.Observation
	// Omitted counts items the source skipped (e.g. beyond a page budget).
	// They're included in the "…and N more" summary.
	Omitted int
	// MaxCursor is the highest cursor value seen (cursor sources only).
	MaxCursor int64
}

// Source fetches observations for a query.
type Source interface {
	Type() string
	// Fetch returns current results for q. For cursor sources, cursor is the
	// exclusive lower bound to fetch from; other sources ignore it.
	Fetch(ctx context.Context, q model.Query, cursor int64) (Result, error)
	// Format turns an observation into a message.
	Format(o model.Observation) sink.Message
	// Summary is the "…and N more" message for items over the per-poll cap.
	Summary(names []string, more int) sink.Message
}

// Cursored is implemented by sources that page by an increasing ID (iNaturalist).
type Cursored interface {
	// InitCursor returns the current maximum ID for q, so polling starts from now.
	InitCursor(ctx context.Context, q model.Query) (int64, error)
}

// Previewer is implemented by cursored sources that can pick a starting cursor for a
// dry run (roughly a day back), so previews show recent results.
type Previewer interface {
	PreviewCursor(ctx context.Context, q model.Query) (int64, error)
}

// Detailer is implemented by sources whose Fetch leaves out details that cost a request
// each. The engine asks for them only for observations it's about to post.
type Detailer interface {
	Detail(ctx context.Context, o model.Observation) (model.Observation, error)
}

// Bulk is implemented by sources that can make many requests in one fetch. They're
// polled last, so they can't use up a shared API allowance before the other feeds run.
type Bulk interface {
	Bulk() bool
}

// Validator checks and canonicalises a query at subscribe time.
type Validator interface {
	Validate(ctx context.Context, q model.Query) (model.Query, error)
}

// ErrInvalidQuery wraps user-facing validation failures.
var ErrInvalidQuery = errors.New("invalid query")

// InvalidQuery returns a user-facing validation error.
func InvalidQuery(msg string) error {
	return &invalidQueryError{msg: msg}
}

type invalidQueryError struct{ msg string }

func (e *invalidQueryError) Error() string { return e.msg }
func (e *invalidQueryError) Unwrap() error { return ErrInvalidQuery }

// Registry maps source types to sources.
type Registry map[string]Source

// Get returns a source by type.
func (r Registry) Get(t string) (Source, bool) {
	s, ok := r[t]
	return s, ok
}

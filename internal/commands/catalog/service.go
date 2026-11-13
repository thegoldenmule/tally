// Package catalog holds the commands and queries behind the catalog, rules,
// week, approval and export API (WP I, PLAN.md sections 5.3, 6.4, 8.1, 9,
// 18). Every state change runs through store.Commander so validation and
// uniqueness checks hold at commit time; the HTTP layer
// (internal/api/catalog) only maps its errors to statuses.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/export"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Kind classifies a command error for the HTTP layer.
type Kind int

// Error kinds.
const (
	// KindNotFound: the target does not exist (404).
	KindNotFound Kind = iota + 1
	// KindConflict: the request is fine but conflicts with current state, such
	// as a duplicate code or a stale entries_hash (409).
	KindConflict
	// KindInvalid: the request is well formed but not acceptable (422).
	KindInvalid
)

// Error is a command failure with a user-facing message.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func notFound(format string, a ...any) error {
	return &Error{KindNotFound, fmt.Sprintf(format, a...)}
}
func conflict(format string, a ...any) error {
	return &Error{KindConflict, fmt.Sprintf(format, a...)}
}
func invalid(format string, a ...any) error {
	return &Error{KindInvalid, fmt.Sprintf(format, a...)}
}

// KindOf returns the [Kind] of err, or 0 when err is not an [*Error]. A
// store version conflict counts as [KindConflict].
func KindOf(err error) Kind {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e.Kind
	case errors.Is(err, store.ErrVersionConflict):
		return KindConflict
	}
	return 0
}

// Service runs the catalog, rule, approval, week and export operations.
type Service struct {
	// Store appends events (store.DB, or storetest.Memory with SQL set).
	Store store.Store
	// DB is the read pool for queries outside a command.
	DB db.DBTX
	// Builder computes DayModels for weeks, rule tests and export settings.
	Builder *daymodel.Builder
	// ExportDir is <data>/exports.
	ExportDir string
	// Exporters by name; nil means [DefaultExporters].
	Exporters map[string]export.Exporter
	// Now is the clock (default time.Now).
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func newID() string { return ulid.Make().String() }

// meta is the envelope metadata of a user command; the actor is the
// request's ([events.ActorFrom]: user unless the API set another).
func (s *Service) meta(ctx context.Context, expected int64, correlation string) events.Meta {
	return events.Meta{
		ExpectedVersion: expected,
		OccurredAt:      s.now().UTC(),
		Source:          events.SourceUser,
		Actor:           events.ActorFrom(ctx),
		CorrelationID:   correlation,
	}
}

func (s *Service) draft(ctx context.Context, stream string, data any, expected int64, correlation string) (events.Draft, error) {
	return events.NewDraft(stream, data, s.meta(ctx, expected, correlation))
}

// run executes fn as one command.
func (s *Service) run(ctx context.Context, fn func(ctx context.Context, tx store.Tx) ([]events.Draft, error)) ([]events.Envelope, error) {
	return s.Store.Command(ctx, fn)
}

// cleanRefs validates and trims an external_refs map.
func cleanRefs(m map[string]string) (map[string]string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || v == "" {
			return nil, invalid("external_refs needs a non-empty exporter name and id")
		}
		out[k] = v
	}
	return out, nil
}

func required(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", invalid("%s must not be empty", field)
	}
	return v, nil
}

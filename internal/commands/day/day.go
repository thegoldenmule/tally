// Package day implements the day-editing commands of WP H (PLAN.md §5.2,
// §8.2, §9): entry create, patch, delete, split, merge, shift and snap;
// accepting, dismissing and undismissing proposals; ignoring conflicts;
// marking and unmarking gaps; and undo/redo by correlation id.
//
// Every command runs inside one [store.Commander.Command] transaction: it
// reads the projections through Tx.DB(), validates, and returns the drafts
// to append, so the checks (expected versions, the approved-day lock,
// accept's inputs_hash) hold at commit time. Each command gets a fresh
// correlation id; undo and redo append compensating events under another
// new correlation id whose causation id is the target action's.
//
// Errors are typed so the API can map them to HTTP statuses: [*InvalidError]
// (422), [*NotFoundError] (404), [*ConflictError] (409), [*LockedError]
// (423). A *store.VersionConflictError (409) can also surface when the
// store's own expected-version check fires.
package day

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Service runs the day commands against a store. The zero value is not
// usable; set Store.
type Service struct {
	// Store runs each command in one write transaction.
	Store store.Commander
	// UpdateSource is the build's default update.source (for the settings
	// defaults, model.DefaultSettings).
	UpdateSource string
	// Now stamps occurred_at (default time.Now).
	Now func() time.Time
	// NewID mints entry ids, gap ids and correlation ids (default a ULID).
	NewID func() string
	// Read is a read handle (the store's read pool). When set, every result
	// carries the inputs_hash of each changed day after the command
	// ([Result.Days]), so a client's next accept is not stale.
	Read db.DBTX
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) newID() string {
	if s.NewID != nil {
		return s.NewID()
	}
	return ulid.Make().String()
}

// Result is what a command changed. Entries are the entries it created or
// changed, as they are after the command; DeletedEntryIDs the entries it
// deleted (including absorbed ones); GapMarks the gap marks it created or
// restored; Dates every local day whose DayModel changed.
type Result struct {
	CorrelationID   string
	Entries         []model.Entry
	DeletedEntryIDs []string
	GapMarks        []model.GapMark
	Dates           []model.LocalDate
	// Days is the DayModel inputs_hash and entries_hash of each of Dates after the commit
	// (empty without [Service.Read]). It is read right after the commit, so
	// a change that commits in between is already included.
	Days []DayHash
}

// DayHash is a day's inputs_hash and entries_hash after a command.
type DayHash struct {
	Date        model.LocalDate
	InputsHash  string
	EntriesHash string
}

// InvalidError is a request the command cannot carry out as given (HTTP 422).
type InvalidError struct {
	// Field names the offending input ("start", "expected_versions.<id>", …).
	Field   string
	Message string
}

// Error implements error.
func (e *InvalidError) Error() string {
	if e.Field == "" {
		return "day: " + e.Message
	}
	return "day: " + e.Field + ": " + e.Message
}

func invalid(field, format string, args ...any) error {
	return &InvalidError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// NotFoundError is an unknown (or deleted) entry, gap mark or correlation
// id (HTTP 404).
type NotFoundError struct {
	Kind string // "entry", "gap mark", "correlation id"
	ID   string
}

// Error implements error.
func (e *NotFoundError) Error() string { return fmt.Sprintf("day: %s %s not found", e.Kind, e.ID) }

// LockedError is a command that would change an approved day (HTTP 423).
// The UI offers "Reopen day" (POST /api/days/{date}/reopen) and retries.
type LockedError struct {
	Date model.LocalDate
}

// Error implements error.
func (e *LockedError) Error() string {
	return fmt.Sprintf("day: %s is approved; reopen it to change it", e.Date)
}

// ConflictReason says why a command conflicts with the current state.
type ConflictReason string

// ConflictReason values.
const (
	// ConflictVersion: an expected version does not match the entry.
	ConflictVersion ConflictReason = "version"
	// ConflictInputsHash: the proposals changed since the client saw them.
	ConflictInputsHash ConflictReason = "inputs_hash"
	// ConflictSuperseded: something changed what the action did since, so
	// it can no longer be undone or redone.
	ConflictSuperseded ConflictReason = "superseded"
	// ConflictAlreadyUndone: undo of an action that is already undone.
	ConflictAlreadyUndone ConflictReason = "already_undone"
	// ConflictNotUndone: redo of an action that is not undone.
	ConflictNotUndone ConflictReason = "not_undone"
)

// VersionMismatch is one entry whose expected version is stale.
type VersionMismatch struct {
	EntryID  string
	Expected int64
	Actual   int64
}

// ConflictError is a command that conflicts with the current state (HTTP
// 409): the client should refetch the day.
type ConflictError struct {
	Reason  ConflictReason
	Message string
	// Versions lists every stale expected version (Reason "version").
	Versions []VersionMismatch
	// Streams lists the streams that changed (Reason "superseded").
	Streams []string
}

// Error implements error.
func (e *ConflictError) Error() string { return "day: " + e.Message }

// IsConflict reports whether err is a 409: a [*ConflictError] or the
// store's version conflict.
func IsConflict(err error) bool {
	var c *ConflictError
	return errors.As(err, &c) || errors.Is(err, store.ErrVersionConflict)
}

// tx is the state of one running command.
type tx struct {
	s       *Service
	ctx     context.Context
	t       store.Tx
	q       db.DBTX
	cid     string
	cause   string
	now     time.Time
	drafts  []events.Draft
	entries map[string]*entryState
	order   []string // entry ids in the order they were first touched
	dates   map[model.LocalDate]bool
	locks   map[model.LocalDate]error
	marks   []model.GapMark

	settings *model.Settings
	loc      *time.Location
}

// run executes fn inside one store command and builds the result.
func (s *Service) run(ctx context.Context, fn func(c *tx) error) (Result, error) {
	return s.runCaused(ctx, "", fn)
}

func (s *Service) runCaused(ctx context.Context, cause string, fn func(c *tx) error) (Result, error) {
	if s.Store == nil {
		return Result{}, errors.New("day: no store")
	}
	var c *tx
	_, err := s.Store.Command(ctx, func(ctx context.Context, t store.Tx) ([]events.Draft, error) {
		c = &tx{s: s, ctx: ctx, t: t, q: t.DB(), cid: s.newID(), cause: cause, now: s.now(),
			entries: map[string]*entryState{}, dates: map[model.LocalDate]bool{}, locks: map[model.LocalDate]error{}}
		if c.q == nil {
			return nil, errors.New("day: the store gives commands no projection reads")
		}
		if err := fn(c); err != nil {
			return nil, err
		}
		return c.drafts, nil
	})
	if err != nil {
		return Result{}, err
	}
	r := c.result()
	r.Days = s.hashes(ctx, r.Dates)
	return r, nil
}

// hashes reads the inputs hash of each date after a commit. A day whose
// hash cannot be computed (unknown system zone) is left out; the client
// then refetches it as usual.
func (s *Service) hashes(ctx context.Context, dates []model.LocalDate) []DayHash {
	out := []DayHash{}
	if s.Read == nil {
		return out
	}
	b := &daymodel.Builder{DB: s.Read, UpdateSource: s.UpdateSource}
	for _, d := range dates {
		snap, err := b.Snapshot(ctx, d)
		if err != nil {
			continue
		}
		out = append(out, DayHash{Date: d, InputsHash: snap.Hash, EntriesHash: daymodel.EntriesHash(d, snap.Inputs.Entries)})
	}
	return out
}

func (c *tx) result() Result {
	r := Result{Entries: []model.Entry{}, DeletedEntryIDs: []string{}, GapMarks: c.marks, Dates: []model.LocalDate{}}
	if r.GapMarks == nil {
		r.GapMarks = []model.GapMark{}
	}
	if len(c.drafts) > 0 {
		r.CorrelationID = c.cid
	}
	for _, id := range c.order {
		st := c.entries[id]
		if !st.changed {
			continue
		}
		if st.Deleted {
			r.DeletedEntryIDs = append(r.DeletedEntryIDs, id)
		} else {
			r.Entries = append(r.Entries, st.entry(id))
		}
	}
	sort.SliceStable(r.Entries, func(i, j int) bool { return r.Entries[i].Start.Before(r.Entries[j].Start) })
	for d := range c.dates {
		r.Dates = append(r.Dates, d)
	}
	slices.SortFunc(r.Dates, func(a, b model.LocalDate) int { return strings.Compare(a.String(), b.String()) })
	return r
}

// cfg loads the settings and the zone once per command.
func (c *tx) cfg() (model.Settings, *time.Location, error) {
	if c.settings == nil {
		st, err := settings.Load(c.ctx, c.q, c.s.UpdateSource)
		if err != nil {
			return model.Settings{}, nil, fmt.Errorf("day: settings: %w", err)
		}
		loc, err := engine.ResolveZone(st.Timezone)
		if err != nil {
			return model.Settings{}, nil, err
		}
		c.settings, c.loc = &st, loc
	}
	return *c.settings, c.loc, nil
}

// lock fails with a [*LockedError] when date is approved, and records the
// date as changed otherwise.
func (c *tx) lock(date model.LocalDate) error {
	if err, ok := c.locks[date]; ok {
		return err
	}
	st, err := days.Load(c.ctx, c.q, date)
	if err != nil {
		return fmt.Errorf("day: day %s: %w", date, err)
	}
	if st.Status == model.DayApproved {
		err = &LockedError{Date: date}
	}
	c.locks[date] = err
	if err == nil {
		c.dates[date] = true
	}
	return err
}

// entry loads a live (not deleted) entry for a command.
func (c *tx) entry(id string) (*entryState, error) {
	st, err := c.entryAny(id)
	if err != nil {
		return nil, err
	}
	if !st.Exists || st.Deleted {
		return nil, &NotFoundError{Kind: "entry", ID: id}
	}
	return st, nil
}

// entryAny loads an entry's projected state, deleted or not (Exists is
// false for an unknown id).
func (c *tx) entryAny(id string) (*entryState, error) {
	if st, ok := c.entries[id]; ok {
		return st, nil
	}
	if id == "" {
		return nil, &NotFoundError{Kind: "entry", ID: id}
	}
	row, ok, err := entries.Get(c.ctx, c.q, id)
	if err != nil {
		return nil, fmt.Errorf("day: entry %s: %w", id, err)
	}
	st := &entryState{}
	if ok {
		st = fromRow(row)
	}
	c.entries[id] = st
	c.order = append(c.order, id)
	return st, nil
}

// checkVersions loads the live entries ids and compares their versions with
// expected; every mismatch is reported in one [*ConflictError].
func (c *tx) checkVersions(ids []string, expected map[string]int64) ([]*entryState, error) {
	seen := map[string]bool{}
	out := make([]*entryState, 0, len(ids))
	var stale []VersionMismatch
	for _, id := range ids {
		if seen[id] {
			return nil, invalid("entry_ids", "entry %s is listed twice", id)
		}
		seen[id] = true
		st, err := c.entry(id)
		if err != nil {
			return nil, err
		}
		want, ok := expected[id]
		if !ok || want <= 0 {
			return nil, invalid("expected_versions."+id, "the expected version of entry %s is required", id)
		}
		if want != st.Version {
			stale = append(stale, VersionMismatch{EntryID: id, Expected: want, Actual: st.Version})
		}
		out = append(out, st)
	}
	if len(stale) > 0 {
		return nil, versionConflict(stale)
	}
	return out, nil
}

func (c *tx) checkVersion(id string, expected int64) (*entryState, error) {
	if expected <= 0 {
		return nil, invalid("expected_version", "expected_version (or If-Match) is required")
	}
	st, err := c.entry(id)
	if err != nil {
		return nil, err
	}
	if expected != st.Version {
		return nil, versionConflict([]VersionMismatch{{EntryID: id, Expected: expected, Actual: st.Version}})
	}
	return st, nil
}

func versionConflict(stale []VersionMismatch) error {
	parts := make([]string, 0, len(stale))
	for _, m := range stale {
		parts = append(parts, fmt.Sprintf("entry %s is at version %d, not %d", m.EntryID, m.Actual, m.Expected))
	}
	return &ConflictError{Reason: ConflictVersion, Versions: stale,
		Message: "the entry changed since you loaded the day (" + strings.Join(parts, "; ") + "); refetch it and try again"}
}

func (c *tx) meta(expected int64) events.Meta {
	return events.Meta{ExpectedVersion: expected, OccurredAt: c.now, Source: events.SourceUser, Actor: events.ActorFrom(c.ctx),
		CorrelationID: c.cid, CausationID: c.cause}
}

// emitEntry appends payload to entry id's stream (new streams must be new)
// and applies it to the tracked state.
func (c *tx) emitEntry(id string, st *entryState, payload any) error {
	expected := st.Version
	if !st.Exists {
		expected = events.ExpectNew
	}
	d, err := events.NewDraft(events.EntryStream(id), payload, c.meta(expected))
	if err != nil {
		return err
	}
	c.drafts = append(c.drafts, d)
	st.apply(payload)
	st.Version++
	st.changed = true
	return nil
}

// emitDay appends payload to the day stream.
func (c *tx) emitDay(date model.LocalDate, payload any) error {
	d, err := events.NewDraft(events.DayStream(date), payload, c.meta(events.ExpectAny))
	if err != nil {
		return err
	}
	c.drafts = append(c.drafts, d)
	c.dates[date] = true
	return nil
}

// newEntry registers a new entry id with an empty state.
func (c *tx) newEntry() (string, *entryState) {
	id := c.s.newID()
	st := &entryState{}
	c.entries[id] = st
	c.order = append(c.order, id)
	return id, st
}

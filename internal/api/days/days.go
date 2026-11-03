// Package days is the day-editing API slice (contract C4; handlers owned by
// WP H0/H): the DayModel, every entry command, gap marks and undo/redo
// (PLAN.md §8.2, §9). Until the handlers land every operation returns 501.
//
// Optimistic concurrency: single-entry commands carry expected_version in
// the body or an If-Match header (the entry version as a decimal string);
// multi-entry commands carry expected_versions. A stale version returns 409;
// a command touching an approved day returns 423 (PLAN.md §5.2).
package days

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"tally/internal/api/apitypes"
	"tally/internal/engine"
	"tally/internal/model"
)

// Deps are the handler dependencies; WP H adds fields here.
type Deps struct {
	// Model computes DayModels (internal/app/daymodel.Builder). Nil leaves
	// getDay a 501 stub (spec generation).
	Model DayModeler
}

// DayModeler computes the DayModel of a local day. It returns
// engine.ErrSystemZoneUnknown (wrapped or not) when the timezone setting
// is "system" and the system zone has no IANA name.
type DayModeler interface {
	Day(ctx context.Context, date model.LocalDate) (model.DayModel, error)
}

// Register registers the slice's operations on api.
func Register(api huma.API, d Deps) {
	h := &handlers{d: d}
	tag := []string{apitypes.TagDays}
	huma.Register(api, huma.Operation{OperationID: "getDay", Method: http.MethodGet, Path: "/api/days/{date}", Tags: tag,
		Summary: "Get the DayModel for a local day", Errors: []int{400, 404, 409}}, h.getDay)
	huma.Register(api, huma.Operation{OperationID: "createEntry", Method: http.MethodPost, Path: "/api/entries", Tags: tag, DefaultStatus: http.StatusCreated,
		Summary: "Create an entry", Errors: apitypes.ErrsCommand}, h.createEntry)
	huma.Register(api, huma.Operation{OperationID: "patchEntry", Method: http.MethodPatch, Path: "/api/entries/{id}", Tags: tag,
		Summary: "Patch an entry (move, resize, project, description, billable)", Errors: apitypes.ErrsCommand}, h.patchEntry)
	huma.Register(api, huma.Operation{OperationID: "deleteEntry", Method: http.MethodDelete, Path: "/api/entries/{id}", Tags: tag,
		Summary: "Delete an entry", Errors: apitypes.ErrsCommand}, h.deleteEntry)
	huma.Register(api, huma.Operation{OperationID: "splitEntry", Method: http.MethodPost, Path: "/api/entries/{id}/split", Tags: tag,
		Summary: "Split an entry at an instant", Errors: apitypes.ErrsCommand}, h.splitEntry)
	huma.Register(api, huma.Operation{OperationID: "mergeEntries", Method: http.MethodPost, Path: "/api/entries/merge", Tags: tag,
		Summary: "Merge entries into the first one", Errors: apitypes.ErrsCommand}, h.mergeEntries)
	huma.Register(api, huma.Operation{OperationID: "shiftEntries", Method: http.MethodPost, Path: "/api/entries/shift", Tags: tag,
		Summary: "Shift entries by a signed number of seconds", Errors: apitypes.ErrsCommand}, h.shiftEntries)
	huma.Register(api, huma.Operation{OperationID: "snapEntries", Method: http.MethodPost, Path: "/api/entries/snap", Tags: tag,
		Summary: "Snap entries to the grid", Errors: apitypes.ErrsCommand}, h.snapEntries)
	huma.Register(api, huma.Operation{OperationID: "acceptProposals", Method: http.MethodPost, Path: "/api/days/{date}/accept", Tags: tag,
		Summary: "Accept proposals as entries (one correlation id)", Errors: apitypes.ErrsCommand}, h.acceptProposals)
	huma.Register(api, huma.Operation{OperationID: "dismissProposals", Method: http.MethodPost, Path: "/api/days/{date}/dismiss", Tags: tag,
		Summary: "Dismiss proposals (proposal.dismissed)", Errors: apitypes.ErrsCommand}, h.dismissProposals)
	huma.Register(api, huma.Operation{OperationID: "undismissProposals", Method: http.MethodPost, Path: "/api/days/{date}/undismiss", Tags: tag,
		Summary: "Show dismissed proposals again (proposal.undismissed)", Errors: apitypes.ErrsCommand}, h.undismissProposals)
	huma.Register(api, huma.Operation{OperationID: "ignoreConflict", Method: http.MethodPost, Path: "/api/days/{date}/conflicts/{id}/ignore", Tags: tag,
		Summary: "Ignore a conflict (conflict.ignored)", Errors: apitypes.ErrsCommand}, h.ignoreConflict)
	huma.Register(api, huma.Operation{OperationID: "unignoreConflict", Method: http.MethodPost, Path: "/api/days/{date}/conflicts/{id}/unignore", Tags: tag,
		Summary: "Show an ignored conflict again (conflict.unignored)", Errors: apitypes.ErrsCommand}, h.unignoreConflict)
	huma.Register(api, huma.Operation{OperationID: "markGap", Method: http.MethodPost, Path: "/api/gaps", Tags: tag, DefaultStatus: http.StatusCreated,
		Summary: "Mark a gap (break, personal, non-billable, unknown)", Errors: apitypes.ErrsCommand}, h.markGap)
	huma.Register(api, huma.Operation{OperationID: "unmarkGap", Method: http.MethodDelete, Path: "/api/gaps/{gap_id}", Tags: tag,
		Summary: "Remove a gap mark", Errors: apitypes.ErrsCommand}, h.unmarkGap)
	huma.Register(api, huma.Operation{OperationID: "undo", Method: http.MethodPost, Path: "/api/undo", Tags: tag,
		Summary: "Undo the events of a correlation id", Errors: apitypes.ErrsCommand}, h.undo)
	huma.Register(api, huma.Operation{OperationID: "redo", Method: http.MethodPost, Path: "/api/redo", Tags: tag,
		Summary: "Redo an undone correlation id", Errors: apitypes.ErrsCommand}, h.redo)
}

type handlers struct{ d Deps }

// DateInput selects a local day.
type DateInput struct {
	Date model.LocalDate `path:"date" format:"date" doc:"Local day, YYYY-MM-DD"`
}

// DayOutput is the DayModel response.
type DayOutput struct {
	Body model.DayModel
}

// EntryRef selects an entry, with optional If-Match.
type EntryRef struct {
	ID      string `path:"id" doc:"Entry ULID"`
	IfMatch string `header:"If-Match" required:"false" doc:"Entry version; alternative to expected_version"`
}

// CreateEntryBody creates an entry. An entry spanning local midnight is split
// at midnight into two entries.
type CreateEntryBody struct {
	Start       time.Time         `json:"start"`
	End         time.Time         `json:"end"`
	ProjectID   string            `json:"project_id,omitempty"`
	TaskID      string            `json:"task_id,omitempty"`
	Description string            `json:"description,omitempty"`
	Billable    *bool             `json:"billable,omitempty" doc:"Default: the project's billable_default"`
	Origin      model.EntryOrigin `json:"origin,omitempty" enum:"user,proposal,import" doc:"Default user"`
}

// CreateEntryInput is the createEntry request.
type CreateEntryInput struct {
	Body CreateEntryBody
}

// PatchEntryBody patches an entry; absent fields are unchanged and an empty
// project_id/task_id clears it.
type PatchEntryBody struct {
	ExpectedVersion *int64     `json:"expected_version,omitempty" doc:"Required unless If-Match is sent"`
	Start           *time.Time `json:"start,omitempty"`
	End             *time.Time `json:"end,omitempty"`
	ProjectID       *string    `json:"project_id,omitempty"`
	TaskID          *string    `json:"task_id,omitempty"`
	Description     *string    `json:"description,omitempty"`
	Billable        *bool      `json:"billable,omitempty"`
}

// PatchEntryInput is the patchEntry request.
type PatchEntryInput struct {
	EntryRef
	Body PatchEntryBody
}

// DeleteEntryInput is the deleteEntry request.
type DeleteEntryInput struct {
	EntryRef
	ExpectedVersion int64 `query:"expected_version" required:"false" doc:"Required unless If-Match is sent"`
}

// SplitEntryBody splits an entry at At (strictly inside it).
type SplitEntryBody struct {
	ExpectedVersion *int64    `json:"expected_version,omitempty"`
	At              time.Time `json:"at"`
}

// SplitEntryInput is the splitEntry request.
type SplitEntryInput struct {
	EntryRef
	Body SplitEntryBody
}

// MergeEntriesBody merges adjacent or overlapping entries; the first id
// survives and covers the union.
type MergeEntriesBody struct {
	EntryIDs         []string                  `json:"entry_ids" minItems:"2"`
	ExpectedVersions apitypes.ExpectedVersions `json:"expected_versions"`
}

// MergeEntriesInput is the mergeEntries request.
type MergeEntriesInput struct {
	Body MergeEntriesBody
}

// ShiftEntriesBody moves entries by DeltaSeconds (negative moves earlier).
type ShiftEntriesBody struct {
	EntryIDs         []string                  `json:"entry_ids" minItems:"1"`
	DeltaSeconds     int64                     `json:"delta_seconds"`
	ExpectedVersions apitypes.ExpectedVersions `json:"expected_versions"`
}

// ShiftEntriesInput is the shiftEntries request.
type ShiftEntriesInput struct {
	Body ShiftEntriesBody
}

// SnapEntriesBody snaps entry edges to the grid (default: grid_minutes).
type SnapEntriesBody struct {
	EntryIDs         []string                  `json:"entry_ids" minItems:"1"`
	GridMinutes      int                       `json:"grid_minutes,omitempty" enum:"5,6,10,15,30,60"`
	ExpectedVersions apitypes.ExpectedVersions `json:"expected_versions"`
}

// SnapEntriesInput is the snapEntries request.
type SnapEntriesInput struct {
	Body SnapEntriesBody
}

// AcceptProposalsBody accepts proposals by id, or all of them.
type AcceptProposalsBody struct {
	ProposalIDs []string `json:"proposal_ids,omitempty"`
	All         bool     `json:"all,omitempty"`
	// InputsHash is DayModel.inputs_hash as the client saw it; a different
	// current hash returns 409 so the user never accepts stale proposals.
	InputsHash string `json:"inputs_hash"`
}

// AcceptProposalsInput is the acceptProposals request.
type AcceptProposalsInput struct {
	DateInput
	Body AcceptProposalsBody
}

// ProposalIDsBody lists deterministic proposal ids of the day.
type ProposalIDsBody struct {
	ProposalIDs []string `json:"proposal_ids" minItems:"1"`
}

// ProposalIDsInput is the dismissProposals/undismissProposals request.
type ProposalIDsInput struct {
	DateInput
	Body ProposalIDsBody
}

// ConflictInput selects one conflict of a day by its deterministic id.
type ConflictInput struct {
	DateInput
	ID string `path:"id" doc:"Conflict.id"`
}

// MarkGapBody marks [start, end) on a day.
type MarkGapBody struct {
	Date  model.LocalDate `json:"date"`
	Start time.Time       `json:"start"`
	End   time.Time       `json:"end"`
	Kind  model.GapKind   `json:"kind" enum:"break,personal,non_billable,unknown_ack"`
}

// MarkGapInput is the markGap request.
type MarkGapInput struct {
	Body MarkGapBody
}

// UnmarkGapInput is the unmarkGap request.
type UnmarkGapInput struct {
	GapID string `path:"gap_id"`
}

// CorrelationBody targets a correlation id.
type CorrelationBody struct {
	CorrelationID string `json:"correlation_id"`
}

// CorrelationInput is the undo/redo request.
type CorrelationInput struct {
	Body CorrelationBody
}

// getDay is the H0 handler (Phase 3): the DayModel from the projections and
// the engine, cached by inputs hash.
func (h *handlers) getDay(ctx context.Context, in *DateInput) (*DayOutput, error) {
	if h.d.Model == nil {
		return nil, apitypes.NotImplemented("getDay")
	}
	if in.Date.IsZero() {
		return nil, huma.Error400BadRequest("date is required")
	}
	dm, err := h.d.Model.Day(ctx, in.Date)
	if errors.Is(err, engine.ErrSystemZoneUnknown) {
		return nil, huma.NewError(http.StatusConflict,
			"The system time zone has no IANA name. Set the timezone setting (for example America/Chicago) to compute days.")
	}
	if err != nil {
		return nil, err
	}
	return &DayOutput{Body: dm}, nil
}

func (h *handlers) createEntry(context.Context, *CreateEntryInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("createEntry")
}

func (h *handlers) patchEntry(context.Context, *PatchEntryInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("patchEntry")
}

func (h *handlers) deleteEntry(context.Context, *DeleteEntryInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("deleteEntry")
}

func (h *handlers) splitEntry(context.Context, *SplitEntryInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("splitEntry")
}

func (h *handlers) mergeEntries(context.Context, *MergeEntriesInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("mergeEntries")
}

func (h *handlers) shiftEntries(context.Context, *ShiftEntriesInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("shiftEntries")
}

func (h *handlers) snapEntries(context.Context, *SnapEntriesInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("snapEntries")
}

func (h *handlers) acceptProposals(context.Context, *AcceptProposalsInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("acceptProposals")
}

func (h *handlers) dismissProposals(context.Context, *ProposalIDsInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("dismissProposals")
}

func (h *handlers) undismissProposals(context.Context, *ProposalIDsInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("undismissProposals")
}

func (h *handlers) ignoreConflict(context.Context, *ConflictInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("ignoreConflict")
}

func (h *handlers) unignoreConflict(context.Context, *ConflictInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("unignoreConflict")
}

func (h *handlers) markGap(context.Context, *MarkGapInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("markGap")
}

func (h *handlers) unmarkGap(context.Context, *UnmarkGapInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("unmarkGap")
}

func (h *handlers) undo(context.Context, *CorrelationInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("undo")
}

func (h *handlers) redo(context.Context, *CorrelationInput) (*apitypes.CommandOutput, error) {
	return nil, apitypes.NotImplemented("redo")
}

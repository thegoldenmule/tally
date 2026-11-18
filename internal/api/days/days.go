// Package days is the day-editing API slice (contract C4; handlers owned by
// WP H0/H): the DayModel, every entry command, gap marks and undo/redo
// (PLAN.md §8.2, §9). The commands themselves live in internal/commands/day;
// this package maps requests onto them and their errors onto HTTP.
//
// Optimistic concurrency: single-entry commands carry expected_version in
// the body or an If-Match header (the entry version as a decimal string);
// multi-entry commands carry expected_versions. A stale version returns 409
// with one error detail per stale entry (location
// body.expected_versions.<id>, value = the current version); a command
// touching an approved day returns 423 with the date as a detail (location
// "date"), and the UI offers "Reopen day" (PLAN.md §5.2). Every successful
// command returns the correlation id that /api/undo and /api/redo take.
package days

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/model"
)

// Deps are the handler dependencies; WP H adds fields here.
type Deps struct {
	// Model computes DayModels (internal/app/daymodel.Builder). Nil leaves
	// getDay a 501 stub (spec generation).
	Model DayModeler
	// Commands runs the day commands. Nil leaves every command a 501 stub.
	Commands *day.Service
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
	huma.Register(api, huma.Operation{OperationID: "deleteEntries", Method: http.MethodPost, Path: "/api/entries/delete", Tags: tag,
		Summary: "Delete several entries (one correlation id, one undo step)", Errors: apitypes.ErrsCommand}, h.deleteEntries)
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
		Summary:     "Ignore a conflict (conflict.ignored)",
		Description: "Repeated Ignore succeeds without another event. If the conflict is gone, the server returns 409 conflict_gone. Refetch the day to see its current conflicts.",
		Errors:      apitypes.ErrsCommand}, h.ignoreConflict)
	huma.Register(api, huma.Operation{OperationID: "unignoreConflict", Method: http.MethodPost, Path: "/api/days/{date}/conflicts/{id}/unignore", Tags: tag,
		Summary: "Show an ignored conflict again (conflict.unignored)", Errors: apitypes.ErrsCommand}, h.unignoreConflict)
	huma.Register(api, huma.Operation{OperationID: "resolveConflict", Method: http.MethodPost, Path: "/api/days/{date}/conflicts/{id}/resolve", Tags: tag,
		Summary:     "Resolve a conflict: give its time to one party or split it evenly (one correlation id)",
		Description: "Give uses entry_id for an overlap and candidate_id for a candidate. A legacy key with an optional rule_id must match exactly one candidate when candidate_id is omitted. For a candidate split, send the displayed candidate_ids to guard against changes. Omitting candidate_ids splits among the current parties. A missing conflict returns 409 conflict_gone. A stale candidate_id or mismatched candidate_ids returns 409 party_gone. Refetch the day after either response. Ambiguous legacy selectors return 422.",
		Errors:      apitypes.ErrsCommand}, h.resolveConflict)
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
	Origin      model.EntryOrigin `json:"origin,omitempty" enum:"user" doc:"Only user (the default); proposals are accepted with POST /api/days/{date}/accept"`
}

// CreateEntryInput is the createEntry request.
type CreateEntryInput struct {
	Body CreateEntryBody
}

// PatchEntryBody patches an entry; absent fields are unchanged.
// project_id and task_id are nullable: null clears the field (so does "",
// kept for older clients). Changing the project without sending billable
// applies the new project's billable_default.
type PatchEntryBody struct {
	ExpectedVersion *int64     `json:"expected_version,omitempty" doc:"Required unless If-Match is sent"`
	Start           *time.Time `json:"start,omitempty"`
	End             *time.Time `json:"end,omitempty"`
	ProjectID       NullableID `json:"project_id,omitzero" required:"false" doc:"Absent: unchanged; null: clear"`
	TaskID          NullableID `json:"task_id,omitzero" required:"false" doc:"Absent: unchanged; null: clear"`
	Description     *string    `json:"description,omitempty"`
	Billable        *bool      `json:"billable,omitempty"`
}

// NullableID is an id field of a patch that tells absent (Set false:
// unchanged) from null (Set, empty Value: clear). In the spec it is a
// nullable string.
type NullableID struct {
	Set   bool
	Value string
}

// UnmarshalJSON implements json.Unmarshaler. encoding/json calls it for a
// JSON null too, which is what tells null apart from an absent field.
func (n *NullableID) UnmarshalJSON(b []byte) error {
	n.Set = true
	if string(b) == "null" {
		n.Value = ""
		return nil
	}
	return json.Unmarshal(b, &n.Value)
}

// MarshalJSON implements json.Marshaler (an empty value is null).
func (n NullableID) MarshalJSON() ([]byte, error) {
	if n.Value == "" {
		return []byte("null"), nil
	}
	return json.Marshal(n.Value)
}

// IsZero reports an absent field (for omitzero).
func (n NullableID) IsZero() bool { return !n.Set }

// Schema implements huma.SchemaProvider: a nullable string.
func (NullableID) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Nullable: true}
}

func (n NullableID) ptr() *string {
	if !n.Set {
		return nil
	}
	v := n.Value
	return &v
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

// DeleteEntriesBody deletes several entries in one command, so a
// multi-delete is one correlation id and one undo step.
type DeleteEntriesBody struct {
	EntryIDs         []string                  `json:"entry_ids" minItems:"1"`
	ExpectedVersions apitypes.ExpectedVersions `json:"expected_versions"`
}

// DeleteEntriesInput is the deleteEntries request.
type DeleteEntriesInput struct {
	Body DeleteEntriesBody
}

// MergeEntriesBody merges entries of one day: the earliest-starting entry
// survives (the first listed on a tie) and covers from the earliest start
// to the latest end; the others are deleted.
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

// ResolveConflictBody settles a conflict in one command (one undo step).
// "give" gives the conflict's time to one party, named by value (never by
// position, which live capture can change): for an overlap, entry_id (one
// of the conflict's entry_ids), whose overlapping entry then loses the
// overlap; otherwise candidate_id selects whose key to book the conflict's
// uncovered time to. Legacy key and optional rule_id are accepted when
// candidate_id is omitted and exactly one candidate matches. "split_even"
// divides the time evenly among the parties (an overlap: the earlier entry
// keeps the first half). For candidate conflicts, supplied candidate_ids
// must match the current candidates.
// A conflict that is no longer current is a 409
// (reason conflict_gone), a party that is no longer one of its parties a
// 409 (reason party_gone); a conflict with no parties is a 422.
type ResolveConflictBody struct {
	Resolution   day.ResolutionKind `json:"resolution" enum:"give,split_even"`
	EntryID      string             `json:"entry_id,omitempty" doc:"give, overlap: the entry that gets the time"`
	CandidateID  string             `json:"candidate_id,omitempty" doc:"give, candidates: the candidate_id from the conflict's current candidates. Takes precedence over key and rule_id."`
	CandidateIDs []string           `json:"candidate_ids,omitempty" doc:"split_even, candidates: optional candidate IDs shown to the user, in any order. Omit to split among the current candidates."`
	Key          *model.ProjectKey  `json:"key,omitempty" doc:"give, legacy candidate selector: the candidate key, used when candidate_id is omitted"`
	RuleID       string             `json:"rule_id,omitempty" doc:"give, legacy candidate selector: optional rule to narrow the key to one candidate"`
}

// ResolveConflictInput is the resolveConflict request.
type ResolveConflictInput struct {
	ConflictInput
	Body ResolveConflictBody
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

package events

import (
	"encoding/json"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// User-action event types (PLAN.md §5.3): produced by the user or by
// accepting an engine suggestion.
const (
	TypeEntryCreated        = "entry.created"
	TypeEntryUpdated        = "entry.updated"
	TypeEntrySplit          = "entry.split"
	TypeEntryMerged         = "entry.merged"
	TypeEntryDeleted        = "entry.deleted"
	TypeGapMarked           = "gap.marked"
	TypeGapUnmarked         = "gap.unmarked"
	TypeDayApproved         = "day.approved"
	TypeDayReopened         = "day.reopened"
	TypeExportCompleted     = "export.completed"
	TypeClientCreated       = "client.created"
	TypeClientUpdated       = "client.updated"
	TypeClientArchived      = "client.archived"
	TypeProjectCreated      = "project.created"
	TypeProjectUpdated      = "project.updated"
	TypeProjectArchived     = "project.archived"
	TypeTaskCreated         = "task.created"
	TypeTaskUpdated         = "task.updated"
	TypeTaskArchived        = "task.archived"
	TypeRuleCreated         = "rule.created"
	TypeRuleUpdated         = "rule.updated"
	TypeRuleDeleted         = "rule.deleted"
	TypeSettingsChanged     = "settings.changed"
	TypeUndoApplied         = "undo.applied"
	TypeRedoApplied         = "redo.applied"
	TypeRepoUpdated         = "repo.updated"
	TypeEntryRestored       = "entry.restored"
	TypeProposalDismissed   = "proposal.dismissed"
	TypeProposalUndismissed = "proposal.undismissed"
	TypeConflictIgnored     = "conflict.ignored"
	TypeConflictUnignored   = "conflict.unignored"
	TypeClientUnarchived    = "client.unarchived"
	TypeProjectUnarchived   = "project.unarchived"
	TypeTaskUnarchived      = "task.unarchived"
)

// EntryCreatedV1 creates an entry; the entry id is in the stream name.
// Entries that would span local midnight are split before this is emitted
// (PLAN.md §6.3).
type EntryCreatedV1 struct {
	Date        model.LocalDate   `json:"date"`
	Start       time.Time         `json:"start"`
	End         time.Time         `json:"end"`
	ProjectID   string            `json:"project_id,omitempty"`
	TaskID      string            `json:"task_id,omitempty"`
	Description string            `json:"description"`
	Billable    bool              `json:"billable"`
	Origin      model.EntryOrigin `json:"origin" enum:"user,proposal,import"`
	// ProposalSnapshot is set when Origin is "proposal".
	ProposalSnapshot *model.ProposalSnapshot `json:"proposal_snapshot,omitempty"`
}

// EntryUpdatedV1 patches an entry: nil fields are unchanged. Moves and
// resizes are Start/End patches. An empty ProjectID or TaskID clears it.
type EntryUpdatedV1 struct {
	Date        *model.LocalDate `json:"date,omitempty"`
	Start       *time.Time       `json:"start,omitempty"`
	End         *time.Time       `json:"end,omitempty"`
	ProjectID   *string          `json:"project_id,omitempty"`
	TaskID      *string          `json:"task_id,omitempty"`
	Description *string          `json:"description,omitempty"`
	Billable    *bool            `json:"billable,omitempty"`
}

// EntrySplitV1 cuts an entry at At: this entry now ends at At, and the
// remainder is NewEntryID, created by an entry.created with the same
// correlation id.
type EntrySplitV1 struct {
	At         time.Time `json:"at"`
	NewEntryID string    `json:"new_entry_id"`
}

// EntryMergedV1 makes this entry cover [Start, End) and absorbs AbsorbedIDs;
// each absorbed entry also gets an entry.deleted (reason "merged") with the
// same correlation id.
type EntryMergedV1 struct {
	AbsorbedIDs []string  `json:"absorbed_ids"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

// EntryDeletedV1 deletes an entry (soft delete in the projection).
type EntryDeletedV1 struct {
	Reason string `json:"reason" doc:"user|merged|undo|…"`
}

// EntryRestoredV1 undoes an entry.deleted (alone, or the entry.deleted of an
// absorbed entry when an entry.merged is undone). Projector semantics: the
// entry's deleted flag is cleared and every other field keeps the value it
// had when it was deleted (deletion is a soft delete, so the row keeps them).
// Restoring an entry that is not deleted is a no-op. Undo of a merge appends
// entry.updated (start/end back) on the surviving entry plus entry.restored
// on each absorbed entry, under one correlation id.
type EntryRestoredV1 struct {
	Reason string `json:"reason" doc:"undo|…"`
}

// RepoUpdatedV1 records the user's ignore toggle for a repo (PATCH
// /api/repos/{id}), stream "repo:<repo_id>". Ignored repos produce no
// activity lanes or proposals.
type RepoUpdatedV1 struct {
	Ignored bool `json:"ignored"`
}

// ProposalDismissedV1 hides engine proposals of the day (the ✕ on a
// suggestion). IDs are the deterministic Proposal.ID values. Ranges record
// the time and project of each dismissed proposal: the engine suggests that
// project in that time no more, whatever later activity does to the
// proposal's range. Events written before Ranges existed only match by id, so they stop
// matching once the proposal's range or key changes.
type ProposalDismissedV1 struct {
	ProposalIDs []string         `json:"proposal_ids"`
	Ranges      []DismissedRange `json:"ranges,omitempty" doc:"time and project of each dismissed proposal, keyed by its id"`
}

// DismissedRange is the time a dismissed proposal covered and the project
// it suggested ("" for an unassigned proposal).
type DismissedRange struct {
	ProposalID string    `json:"proposal_id"`
	ProjectID  string    `json:"project_id"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
}

// ProposalUndismissedV1 shows dismissed proposals again.
type ProposalUndismissedV1 struct {
	ProposalIDs []string `json:"proposal_ids"`
}

// ConflictIgnoredV1 hides one conflict of the day ("ignore" in the conflicts
// drawer), keyed by the deterministic Conflict.ID.
type ConflictIgnoredV1 struct {
	ConflictID string `json:"conflict_id"`
}

// ConflictUnignoredV1 shows an ignored conflict again.
type ConflictUnignoredV1 struct {
	ConflictID string `json:"conflict_id"`
}

// GapMarkedV1 marks a stretch without entries as break, personal, … .
type GapMarkedV1 struct {
	GapID string        `json:"gap_id"`
	Start time.Time     `json:"start"`
	End   time.Time     `json:"end"`
	Kind  model.GapKind `json:"kind" enum:"break,personal,non_billable,unknown_ack"`
}

// GapUnmarkedV1 removes a gap mark.
type GapUnmarkedV1 struct {
	GapID string `json:"gap_id"`
}

// DayApprovedV1 approves a day. EntriesHash is a snapshot of what was
// approved; entry commands on the day now return 423 until day.reopened.
type DayApprovedV1 struct {
	EntriesHash string   `json:"entries_hash"`
	EntryIDs    []string `json:"entry_ids"`
}

// DayReopenedV1 reopens an approved day; EntriesHash is the hash at reopen time.
type DayReopenedV1 struct {
	EntriesHash string `json:"entries_hash"`
}

// ExportCompletedV1 records what was exported where, for idempotent
// re-exports (PLAN.md §18). One event per exported day.
type ExportCompletedV1 struct {
	Exporter string   `json:"exporter" doc:"csv|json|…"`
	EntryIDs []string `json:"entry_ids"`
	Artifact string   `json:"artifact" doc:"file path under <data>/exports"`
}

// ClientCreatedV1 creates a catalog client; the id is in the stream name.
type ClientCreatedV1 struct {
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ClientUpdatedV1 patches a client. Patch semantics for every *Updated
// catalog event: an absent (nil) field is unchanged; a present field
// replaces the value, so ExternalRefs {} clears the map and an empty
// ClientID/ProjectID string clears the reference.
type ClientUpdatedV1 struct {
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"present: replaces the whole map ({} clears)"`
}

// ClientArchivedV1 archives a client (it stays referenced by old entries).
type ClientArchivedV1 struct{}

// ClientUnarchivedV1 makes an archived client active again (CCR MCP-2).
type ClientUnarchivedV1 struct{}

// ProjectCreatedV1 creates a project.
type ProjectCreatedV1 struct {
	ClientID        string            `json:"client_id,omitempty"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ProjectUpdatedV1 patches a project (see [ClientUpdatedV1]).
type ProjectUpdatedV1 struct {
	ClientID        *string            `json:"client_id,omitempty"`
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"present: replaces the whole map ({} clears)"`
}

// ProjectArchivedV1 archives a project.
type ProjectArchivedV1 struct{}

// ProjectUnarchivedV1 makes an archived project active again (CCR MCP-2).
type ProjectUnarchivedV1 struct{}

// TaskCreatedV1 creates a task in a project.
type TaskCreatedV1 struct {
	ProjectID       string            `json:"project_id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// TaskUpdatedV1 patches a task (see [ClientUpdatedV1]).
type TaskUpdatedV1 struct {
	ProjectID       *string            `json:"project_id,omitempty"`
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"present: replaces the whole map ({} clears)"`
}

// TaskArchivedV1 archives a task.
type TaskArchivedV1 struct{}

// TaskUnarchivedV1 makes an archived task active again (CCR MCP-2).
type TaskUnarchivedV1 struct{}

// RuleCreatedV1 creates a rule (PLAN.md §6.4); the JSON is the rule itself.
type RuleCreatedV1 struct {
	model.Rule
}

// RuleUpdatedV1 replaces a rule.
type RuleUpdatedV1 struct {
	model.Rule
}

// RuleDeletedV1 deletes a rule.
type RuleDeletedV1 struct{}

// SettingsChangedV1 sets one setting. Key is a dotted name from
// model.SettingKeys; Value is its JSON value in the model.Settings shape.
type SettingsChangedV1 struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// UndoAppliedV1 is appended to the target stream before the compensating
// events, which follow with a new correlation id.
type UndoAppliedV1 struct {
	TargetCorrelationID string `json:"target_correlation_id"`
}

// RedoAppliedV1 is appended before the re-applied events.
type RedoAppliedV1 struct {
	TargetCorrelationID string `json:"target_correlation_id"`
}

func init() {
	ua := WithCategory(CategoryUserAction)
	entry := WithStream("entry:<ulid>")
	day := WithStream("day:<YYYY-MM-DD>")
	cat := WithStream("catalog:<id>")
	rule := WithStream("rule:<id>")
	Register[EntryCreatedV1](TypeEntryCreated, 1, ua, entry, WithDoc("A timesheet entry was created (by the user, by accepting a proposal, or by import)."))
	Register[EntryUpdatedV1](TypeEntryUpdated, 1, ua, entry, WithDoc("An entry was patched; moves and resizes are start/end patches."))
	Register[EntrySplitV1](TypeEntrySplit, 1, ua, entry, WithDoc("An entry was cut at `at`; the remainder is new_entry_id (paired entry.created, same correlation id)."))
	Register[EntryMergedV1](TypeEntryMerged, 1, ua, entry, WithDoc("An entry absorbed others (each absorbed entry gets entry.deleted, same correlation id)."))
	Register[EntryDeletedV1](TypeEntryDeleted, 1, ua, entry, WithDoc("An entry was deleted (soft delete)."))
	Register[RepoUpdatedV1](TypeRepoUpdated, 1, ua, WithStream("repo:<repo_id>"), WithDoc("The user ignored or un-ignored a repository."))
	Register[EntryRestoredV1](TypeEntryRestored, 1, ua, entry, WithDoc("A deleted entry was restored with the fields it had when deleted (undo of entry.deleted or of a merge)."))
	Register[ProposalDismissedV1](TypeProposalDismissed, 1, ua, day, WithDoc("Engine proposals of the day were dismissed; the engine no longer suggests their project in their time."))
	Register[ProposalUndismissedV1](TypeProposalUndismissed, 1, ua, day, WithDoc("Dismissed proposals were shown again."))
	Register[ConflictIgnoredV1](TypeConflictIgnored, 1, ua, day, WithDoc("A conflict of the day was ignored; the engine leaves it out."))
	Register[ConflictUnignoredV1](TypeConflictUnignored, 1, ua, day, WithDoc("An ignored conflict was shown again."))
	Register[GapMarkedV1](TypeGapMarked, 1, ua, day, WithDoc("A gap was marked (break, personal, non-billable, or acknowledged unknown)."))
	Register[GapUnmarkedV1](TypeGapUnmarked, 1, ua, day, WithDoc("A gap mark was removed."))
	Register[DayApprovedV1](TypeDayApproved, 1, ua, day, WithDoc("A day was approved; entry commands on it are locked (423) until reopened."))
	Register[DayReopenedV1](TypeDayReopened, 1, ua, day, WithDoc("An approved day was reopened."))
	Register[ExportCompletedV1](TypeExportCompleted, 1, ua, day, WithDoc("Approved entries of the day were exported."))
	Register[ClientCreatedV1](TypeClientCreated, 1, ua, cat, WithDoc("A client was created."))
	Register[ClientUpdatedV1](TypeClientUpdated, 1, ua, cat, WithDoc("A client was patched."))
	Register[ClientArchivedV1](TypeClientArchived, 1, ua, cat, WithDoc("A client was archived."))
	Register[ProjectCreatedV1](TypeProjectCreated, 1, ua, cat, WithDoc("A project was created."))
	Register[ProjectUpdatedV1](TypeProjectUpdated, 1, ua, cat, WithDoc("A project was patched."))
	Register[ProjectArchivedV1](TypeProjectArchived, 1, ua, cat, WithDoc("A project was archived."))
	Register[TaskCreatedV1](TypeTaskCreated, 1, ua, cat, WithDoc("A task was created."))
	Register[TaskUpdatedV1](TypeTaskUpdated, 1, ua, cat, WithDoc("A task was patched."))
	Register[TaskArchivedV1](TypeTaskArchived, 1, ua, cat, WithDoc("A task was archived."))
	Register[ClientUnarchivedV1](TypeClientUnarchived, 1, ua, cat, WithDoc("An archived client was made active again (undoes client.archived)."))
	Register[ProjectUnarchivedV1](TypeProjectUnarchived, 1, ua, cat, WithDoc("An archived project was made active again (undoes project.archived)."))
	Register[TaskUnarchivedV1](TypeTaskUnarchived, 1, ua, cat, WithDoc("An archived task was made active again (undoes task.archived)."))
	Register[RuleCreatedV1](TypeRuleCreated, 1, ua, rule, WithDoc("A mapping rule was created."))
	Register[RuleUpdatedV1](TypeRuleUpdated, 1, ua, rule, WithDoc("A mapping rule was replaced."))
	Register[RuleDeletedV1](TypeRuleDeleted, 1, ua, rule, WithDoc("A mapping rule was deleted."))
	Register[SettingsChangedV1](TypeSettingsChanged, 1, ua, WithStream(SettingsStream), WithDoc("One setting changed (dotted key, JSON value)."))
	Register[UndoAppliedV1](TypeUndoApplied, 1, ua, WithStream("(target stream)"), WithDoc("An undo of target_correlation_id; compensating events follow with a new correlation id."))
	Register[RedoAppliedV1](TypeRedoApplied, 1, ua, WithStream("(target stream)"), WithDoc("A redo of target_correlation_id; re-applied events follow with a new correlation id."))
}

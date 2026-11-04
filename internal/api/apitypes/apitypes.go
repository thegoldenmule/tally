// Package apitypes holds request and response types shared by several API
// slices (contract C4), plus the stub helper. Slice-specific types live in
// the slice packages; domain types come from internal/model.
package apitypes

import (
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/model"
)

// NotImplemented is the stub response of every operation until its work
// package lands (HTTP 501).
func NotImplemented(operationID string) error {
	return huma.Error501NotImplemented(operationID + " is not implemented yet")
}

// Tags group operations in the spec, one per slice owner.
const (
	TagDays         = "days"
	TagCatalog      = "catalog"
	TagIntegrations = "integrations"
	TagSystem       = "system"
	TagSettings     = "settings"
	TagSources      = "sources"
	TagLive         = "live"
)

// Common error statuses.
var (
	// ErrsCommand are the errors of an entry/day command: validation (400,
	// 422), unknown target (404), stale expected version (409), approved day (423).
	ErrsCommand = []int{400, 404, 409, 422, 423}
	// ErrsRead are the errors of a read by id.
	ErrsRead = []int{400, 404}
	// ErrsCreate are the errors of a create.
	ErrsCreate = []int{400, 409, 422}
)

// CommandResult is the response of every state-changing day/entry command.
// The UI keeps CorrelationID for undo/redo (PLAN.md §8.2) and may apply the
// returned entries (with their new versions) before the SSE-driven refetch.
type CommandResult struct {
	CorrelationID string `json:"correlation_id" doc:"Groups the appended events; pass to /api/undo"`
	// Entries are the entries the command created or changed, after the
	// command (deleted entries are listed in DeletedEntryIDs instead).
	Entries         []model.Entry     `json:"entries"`
	DeletedEntryIDs []string          `json:"deleted_entry_ids"`
	GapMarks        []model.GapMark   `json:"gap_marks"`
	Dates           []model.LocalDate `json:"dates" doc:"Days whose DayModel changed"`
	// Days carries the DayModel.inputs_hash of each changed day after the
	// command, so a client can send a fresh hash with its next accept
	// without refetching first (WP H, additive).
	Days []DayHash `json:"days"`
}

// DayHash is a day's DayModel.inputs_hash and entries_hash after a command.
type DayHash struct {
	Date       model.LocalDate `json:"date"`
	InputsHash string          `json:"inputs_hash"`
	// EntriesHash is the day's DayModel entries_hash after the command (WP
	// L), so an approve right after the user's own edit is not stale.
	EntriesHash string `json:"entries_hash"`
}

// CommandOutput wraps [CommandResult] as a huma response.
type CommandOutput struct {
	Body CommandResult
}

// ExpectedVersions maps entry ids to the stream versions the client saw,
// for multi-entry commands (PLAN.md §5.2).
type ExpectedVersions map[string]int64

// DayChangedEvent is the SSE "day.changed" event: refetch that day.
type DayChangedEvent struct {
	Date model.LocalDate `json:"date"`
}

// DaysChangedEvent is the SSE "days.changed" event: a change that affects
// every day (settings, mapping rules, the catalog, a repo toggle) happened;
// refetch every day and week the page shows.
type DaysChangedEvent struct {
	At time.Time `json:"at"`
}

// LiveChangedEvent is the SSE "live.changed" event: refetch /api/live.
type LiveChangedEvent struct {
	At time.Time `json:"at"`
}

// IntegrationChangedEvent is the SSE "integration.changed" event: refetch
// /api/integrations/claude.
type IntegrationChangedEvent struct {
	Health string `json:"health" enum:"ok,degraded,broken"`
}

// UpdateState is the self-update state machine (PLAN.md §12).
type UpdateState string

// UpdateState values.
const (
	UpdateIdle        UpdateState = "idle"
	UpdateChecking    UpdateState = "checking"
	UpdateAvailable   UpdateState = "available"
	UpdateDownloading UpdateState = "downloading"
	UpdateApplying    UpdateState = "applying"
	UpdateRestarting  UpdateState = "restarting"
	UpdateFailed      UpdateState = "failed"
	UpdateUpToDate    UpdateState = "up_to_date"
	UpdateDisabled    UpdateState = "disabled"
)

// UpdateStatus is the update status (GET /api/system and the SSE
// "update.status" event).
type UpdateStatus struct {
	State          UpdateState `json:"state" enum:"idle,checking,available,downloading,applying,restarting,failed,up_to_date,disabled"`
	Source         string      `json:"source" doc:"update.source setting"`
	Channel        string      `json:"channel" enum:"stable,beta"`
	CurrentVersion string      `json:"current_version"`
	LatestVersion  string      `json:"latest_version,omitempty"`
	ReleaseNotes   string      `json:"release_notes,omitempty"`
	CheckedAt      *time.Time  `json:"checked_at,omitempty"`
	CanRollback    bool        `json:"can_rollback" doc:"bin/tally.prev exists and is still offered: until 7 days after update-ok"`
	Error          string      `json:"error,omitempty"`
}

// ToastEvent is the SSE "toast" event: a transient message for the UI.
type ToastEvent struct {
	Level   string `json:"level" enum:"info,success,warning,error"`
	Message string `json:"message"`
}

package model

import "time"

// EntryOrigin records how an entry came to exist.
type EntryOrigin string

// EntryOrigin values.
const (
	OriginUser     EntryOrigin = "user"
	OriginProposal EntryOrigin = "proposal"
	OriginImport   EntryOrigin = "import"
)

// Entry is a timesheet block the user owns (the "Timesheet" lane). Entries are
// always pinned: the engine never moves them and subtracts them from its
// proposals (PLAN.md §6.1 step 6). Version is the entry stream's version and is
// the value commands send back as expected_version (PLAN.md §5.2).
type Entry struct {
	ID          string      `json:"id" doc:"Entry ULID"`
	Version     int64       `json:"version" doc:"Stream version; send it back as expected_version"`
	Date        LocalDate   `json:"date"`
	Start       time.Time   `json:"start"`
	End         time.Time   `json:"end"`
	ProjectID   string      `json:"project_id,omitempty" doc:"Empty means no project yet"`
	TaskID      string      `json:"task_id,omitempty"`
	Description string      `json:"description"`
	Billable    bool        `json:"billable"`
	Origin      EntryOrigin `json:"origin" enum:"user,proposal,import"`
}

// ProposalSnapshot is stored on entry.created when an entry is accepted from an
// engine proposal, so the evidence survives later engine changes.
type ProposalSnapshot struct {
	EngineVersion int        `json:"engine_version"`
	ProposalID    string     `json:"proposal_id"`
	Confidence    Confidence `json:"confidence" enum:"high,medium,low"`
	Evidence      []Evidence `json:"evidence"`
}

// GapKind classifies a gap mark (PLAN.md §5.3 gap.marked).
type GapKind string

// GapKind values.
const (
	GapBreak       GapKind = "break"
	GapPersonal    GapKind = "personal"
	GapNonBillable GapKind = "non_billable"
	GapUnknownAck  GapKind = "unknown_ack"
)

// GapMark is a user's statement about a stretch of time without an entry
// (break, personal, …). Gap marks are pinned like entries.
type GapMark struct {
	GapID string    `json:"gap_id" doc:"Gap mark ULID"`
	Date  LocalDate `json:"date"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Kind  GapKind   `json:"kind" enum:"break,personal,non_billable,unknown_ack"`
}

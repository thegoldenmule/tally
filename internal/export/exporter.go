// Package export is the exporter seam (contract C6, PLAN.md §18). v1 ships
// CSV and JSON exporters (WP I); a future Bizinta exporter implements the
// same interface and goes through the egress allowlist like everything else.
//
// Only approved days are exported. Durations are exported as stored, with no
// extra rounding (the grid already governs them). After a successful export
// the caller appends one export.completed event per day, which makes
// re-exports idempotent.
package export

import (
	"context"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// ApprovedEntry is one entry of an approved day, resolved against the catalog.
type ApprovedEntry struct {
	ID          string          `json:"id"`
	Date        model.LocalDate `json:"date"`
	ClientCode  string          `json:"client_code,omitempty"`
	ProjectCode string          `json:"project_code,omitempty"`
	TaskCode    string          `json:"task_code,omitempty"`
	Description string          `json:"description"`
	Start       time.Time       `json:"start"`
	End         time.Time       `json:"end"`
	Billable    bool            `json:"billable"`
	// ExternalRefs merges the catalog refs of client, project and task, e.g.
	// {"bizinta": "<id>"} once mapped.
	ExternalRefs map[string]string `json:"external_refs,omitempty"`
}

// Capabilities describes what an exporter supports.
type Capabilities struct {
	// SupportsDrafts: the target can hold unsubmitted drafts.
	SupportsDrafts bool `json:"supports_drafts"`
	// SupportsUpdate: re-exporting an entry updates it instead of duplicating.
	SupportsUpdate bool `json:"supports_update"`
	// WritesFile: the exporter produces a file in Options.Dir.
	WritesFile bool `json:"writes_file"`
}

// Options controls one export run.
type Options struct {
	From model.LocalDate
	To   model.LocalDate // inclusive
	// Dir is <data>/exports for file exporters.
	Dir string
	// Location is the configured time zone, for local-time columns.
	Location *time.Location
	// Now names the artifact deterministically in tests.
	Now time.Time
}

// Result describes a finished export.
type Result struct {
	Exporter string `json:"exporter"`
	// Artifact is the file path written (file exporters) or a remote reference.
	Artifact string   `json:"artifact"`
	EntryIDs []string `json:"entry_ids"`
}

// Exporter exports approved entries.
type Exporter interface {
	// Name is the exporter id used in export.completed and the API format
	// ("csv", "json", later "bizinta").
	Name() string
	Capabilities() Capabilities
	// Export writes entries (already filtered to approved days in
	// [Options.From, Options.To], sorted by start) and reports the result.
	Export(ctx context.Context, entries []ApprovedEntry, opts Options) (Result, error)
}

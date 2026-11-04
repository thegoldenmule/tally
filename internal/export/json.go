package export

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// JSON writes approved entries as a JSON document in Options.Dir.
type JSON struct{}

// jsonEntry is one entry of the JSON export.
type jsonEntry struct {
	ID              string            `json:"id"`
	Date            model.LocalDate   `json:"date"`
	Start           string            `json:"start"`
	End             string            `json:"end"`
	DurationSeconds json.Number       `json:"duration_seconds"`
	ClientCode      string            `json:"client_code,omitempty"`
	ProjectCode     string            `json:"project_code,omitempty"`
	TaskCode        string            `json:"task_code,omitempty"`
	Description     string            `json:"description"`
	Billable        bool              `json:"billable"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

type jsonDoc struct {
	Exporter string      `json:"exporter"`
	From     string      `json:"from"`
	To       string      `json:"to"`
	Timezone string      `json:"timezone"`
	Entries  []jsonEntry `json:"entries"`
}

// Name implements [Exporter].
func (JSON) Name() string { return "json" }

// Capabilities implements [Exporter].
func (JSON) Capabilities() Capabilities { return Capabilities{WritesFile: true} }

// Export implements [Exporter]. Start and end are RFC 3339 (nanoseconds when present) in the configured
// zone; duration_seconds is end minus start exactly as stored.
func (JSON) Export(_ context.Context, entries []ApprovedEntry, o Options) (Result, error) {
	loc := location(o)
	doc := jsonDoc{Exporter: "json", From: o.From.String(), To: o.To.String(), Timezone: loc.String(), Entries: make([]jsonEntry, 0, len(entries))}
	for _, e := range entries {
		doc.Entries = append(doc.Entries, jsonEntry{
			ID: e.ID, Date: e.Date, Start: e.Start.In(loc).Format(time.RFC3339Nano), End: e.End.In(loc).Format(time.RFC3339Nano),
			DurationSeconds: json.Number(seconds(e)), ClientCode: e.ClientCode, ProjectCode: e.ProjectCode, TaskCode: e.TaskCode,
			Description: e.Description, Billable: e.Billable, ExternalRefs: e.ExternalRefs,
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return Result{}, err
	}
	path, err := writeNew(o, "json", buf.Bytes())
	if err != nil {
		return Result{}, err
	}
	return Result{Exporter: JSON{}.Name(), Artifact: path, EntryIDs: ids(entries)}, nil
}

package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"strings"
	"time"
)

// CSV writes approved entries as a CSV file in Options.Dir.
type CSV struct{}

// CSVHeader is the column order of the CSV export.
var CSVHeader = []string{
	"entry_id", "date", "start", "end", "duration_seconds", "client_code", "project_code", "task_code",
	"description", "billable", "external_refs",
}

// Name implements [Exporter].
func (CSV) Name() string { return "csv" }

// Capabilities implements [Exporter].
func (CSV) Capabilities() Capabilities { return Capabilities{WritesFile: true} }

// Export implements [Exporter]. Start and end are RFC 3339 (nanoseconds when present) in the configured
// zone; duration_seconds is end minus start exactly as stored. Text cells
// that a spreadsheet would read as a formula (leading = + - @, tab or CR)
// get a leading apostrophe.
func (CSV) Export(_ context.Context, entries []ApprovedEntry, o Options) (Result, error) {
	loc := location(o)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(CSVHeader)
	for _, e := range entries {
		billable := "false"
		if e.Billable {
			billable = "true"
		}
		_ = w.Write([]string{
			e.ID, e.Date.String(), e.Start.In(loc).Format(time.RFC3339Nano), e.End.In(loc).Format(time.RFC3339Nano), seconds(e),
			safeCell(e.ClientCode), safeCell(e.ProjectCode), safeCell(e.TaskCode), safeCell(e.Description), billable,
			safeCell(refsString(e.ExternalRefs)),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return Result{}, err
	}
	path, err := writeNew(o, "csv", buf.Bytes())
	if err != nil {
		return Result{}, err
	}
	return Result{Exporter: CSV{}.Name(), Artifact: path, EntryIDs: ids(entries)}, nil
}

func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

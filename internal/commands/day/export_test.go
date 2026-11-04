package day

import (
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections/entries"
)

// FoldEntryForTest folds an entry stream the way undo/redo does, as an
// entries.Row, so tests can compare it with the projection.
func FoldEntryForTest(envs []events.Envelope) entries.Row {
	st := foldEntry(envs)
	id := ""
	if len(envs) > 0 {
		id = strings.TrimPrefix(envs[0].Stream, "entry:")
	}
	r := entries.Row{Entry: st.entry(id), Deleted: st.Deleted}
	return r
}

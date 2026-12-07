package catalog

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/export"
	"github.com/thegoldenmule/tally/internal/model"
	pcatalog "github.com/thegoldenmule/tally/internal/projections/catalog"
	pdays "github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/store"
)

// MaxExportDays bounds one export request.
const MaxExportDays = 366

// DefaultExporters are the v1 file exporters.
func DefaultExporters() map[string]export.Exporter {
	return map[string]export.Exporter{"csv": export.CSV{}, "json": export.JSON{}}
}

// ExportOutcome is the result of [Service.Export].
type ExportOutcome struct {
	Exporter string
	// Artifact is the absolute path of the file.
	Artifact string
	EntryIDs []string
	// Days are the approved days the artifact covers.
	Days []model.LocalDate
	// Skipped are the days in range that are not approved but have entries.
	Skipped []model.LocalDate
	// AlreadyExported are approved days an earlier export by the same
	// exporter already covered (unchanged since their approval).
	AlreadyExported []model.LocalDate
	// Reused is true when one earlier export covers every requested approved
	// day and its file still exists: nothing was written or appended.
	Reused bool
	// Content is the text of the artifact, for copying to the clipboard.
	Content string
}

type priorExport struct {
	artifact string
	entryIDs []string
}

// lastExport returns the latest export.completed of exporter on the day
// stream after its latest day.approved, if any. A re-approval starts over: the
// entries may have changed in between.
func lastExport(evs []events.Envelope, exporter string) (priorExport, bool) {
	var out priorExport
	found := false
	for _, e := range evs {
		switch e.Type {
		case events.TypeDayApproved:
			found = false
		case events.TypeExportCompleted:
			p, err := events.DecodeAs[events.ExportCompletedV1](events.Default, e)
			if err == nil && p.Exporter == exporter {
				out, found = priorExport{p.Artifact, p.EntryIDs}, true
			}
		}
	}
	return out, found
}

// Export writes the approved days of [from, to] with the exporter named
// format into <data>/exports and appends one export.completed per exported
// day. Re-exporting is idempotent: when one earlier export by the same
// exporter (made since each day's last approval) covers every requested
// approved day and its file still exists, that file is returned and nothing is
// appended. Otherwise a full file of all approved days is written, including
// ones exported before.
func (s *Service) Export(ctx context.Context, from, to model.LocalDate, format string) (ExportOutcome, error) {
	exps := s.Exporters
	if exps == nil {
		exps = DefaultExporters()
	}
	exp, ok := exps[format]
	if !ok {
		return ExportOutcome{}, invalid("unknown export format %q", format)
	}
	if to.Before(from) {
		return ExportOutcome{}, invalid("to (%s) is before from (%s)", to, from)
	}
	var dates []model.LocalDate
	for d := from; !to.Before(d); d = d.AddDays(1) {
		if len(dates) == MaxExportDays {
			return ExportOutcome{}, invalid("a range is limited to %d days", MaxExportDays)
		}
		dates = append(dates, d)
	}
	settings, err := s.Builder.Settings(ctx)
	if err != nil {
		return ExportOutcome{}, err
	}
	loc, err := daymodel.Zone(settings)
	if err != nil {
		return ExportOutcome{}, err
	}
	cat, err := pcatalog.Load(ctx, s.DB)
	if err != nil {
		return ExportOutcome{}, err
	}

	out := ExportOutcome{Exporter: exp.Name(), Days: []model.LocalDate{}, Skipped: []model.LocalDate{},
		AlreadyExported: []model.LocalDate{}, EntryIDs: []string{}}
	type dayExport struct {
		date    model.LocalDate
		entries []export.ApprovedEntry
	}
	var all []dayExport
	priors := map[string]priorExport{}
	for _, date := range dates {
		st, err := pdays.Load(ctx, s.DB, date)
		if err != nil {
			return ExportOutcome{}, err
		}
		es, err := entries.ForDate(ctx, s.DB, date)
		if err != nil {
			return ExportOutcome{}, err
		}
		if st.Status != model.DayApproved {
			if len(es) > 0 {
				out.Skipped = append(out.Skipped, date)
			}
			continue
		}
		evs, err := s.Store.ReadStream(ctx, events.DayStream(date), 0)
		if err != nil {
			return ExportOutcome{}, err
		}
		out.Days = append(out.Days, date)
		if prior, done := lastExport(evs, exp.Name()); done {
			out.AlreadyExported = append(out.AlreadyExported, date)
			priors[date.String()] = prior
		}
		all = append(all, dayExport{date: date, entries: resolve(es, cat)})
	}
	if len(out.Days) == 0 {
		return ExportOutcome{}, invalid("no approved days between %s and %s: approve a day first", from, to)
	}
	// Reuse an earlier file only when one export covers every requested
	// approved day and the file still exists; otherwise write a full file.
	if len(priors) == len(all) {
		first := priors[all[0].date.String()]
		same := true
		for _, p := range priors {
			same = same && p.artifact == first.artifact
		}
		path := filepath.Join(s.ExportDir, first.artifact)
		if same {
			if data, err := os.ReadFile(path); err == nil {
				out.Reused, out.Artifact, out.EntryIDs, out.Content = true, path, first.entryIDs, string(data)
				return out, nil
			}
		}
	}

	var rows []export.ApprovedEntry
	for _, d := range all {
		rows = append(rows, d.entries...)
	}
	slices.SortStableFunc(rows, func(a, b export.ApprovedEntry) int { return a.Start.Compare(b.Start) })
	res, err := exp.Export(ctx, rows, export.Options{From: from, To: to, Dir: s.ExportDir, Location: loc, Now: s.now()})
	if err != nil {
		return ExportOutcome{}, err
	}
	// A file exporter's artifact is the file; read it back for Content.
	var data []byte
	if exp.Capabilities().WritesFile {
		if data, err = os.ReadFile(res.Artifact); err != nil {
			_ = os.Remove(res.Artifact)
			return ExportOutcome{}, err
		}
	}
	name := filepath.Base(res.Artifact)
	corr := newID()
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		drafts := make([]events.Draft, 0, len(all))
		for _, d := range all {
			// Still approved? Checked in this transaction; a concurrent export of
			// another format appends to the same stream, so no version is pinned.
			st, err := pdays.Load(ctx, tx.DB(), d.date)
			if err != nil {
				return nil, err
			}
			if st.Status != model.DayApproved {
				return nil, conflict("%s was reopened while exporting", d.date)
			}
			ids := make([]string, len(d.entries))
			for i, e := range d.entries {
				ids[i] = e.ID
			}
			dr, err := s.draft(ctx, events.DayStream(d.date), events.ExportCompletedV1{Exporter: exp.Name(), EntryIDs: ids, Artifact: name}, events.ExpectAny, corr)
			if err != nil {
				return nil, err
			}
			drafts = append(drafts, dr)
		}
		return drafts, nil
	})
	if err != nil {
		_ = os.Remove(res.Artifact)
		return ExportOutcome{}, err
	}
	out.Artifact, out.EntryIDs, out.Content = res.Artifact, res.EntryIDs, string(data)
	if out.EntryIDs == nil {
		out.EntryIDs = []string{}
	}
	return out, nil
}

// resolve turns entries into export rows with catalog codes and the merged
// external refs of client, project and task (the more specific wins).
func resolve(es []model.Entry, cat model.Catalog) []export.ApprovedEntry {
	out := make([]export.ApprovedEntry, 0, len(es))
	for _, e := range es {
		a := export.ApprovedEntry{ID: e.ID, Date: e.Date, Description: e.Description, Start: e.Start.UTC(), End: e.End.UTC(), Billable: e.Billable}
		refs := map[string]string{}
		merge := func(m map[string]string) {
			for k, v := range m {
				refs[k] = v
			}
		}
		if p, ok := findProject(cat, e.ProjectID); ok {
			a.ProjectCode = p.Code
			if c, ok := findClient(cat, p.ClientID); ok {
				a.ClientCode = c.Code
				merge(c.ExternalRefs)
			}
			merge(p.ExternalRefs)
		}
		if t, ok := findTask(cat, e.TaskID); ok {
			a.TaskCode = t.Code
			merge(t.ExternalRefs)
		}
		if len(refs) > 0 {
			a.ExternalRefs = refs
		}
		out = append(out, a)
	}
	return out
}

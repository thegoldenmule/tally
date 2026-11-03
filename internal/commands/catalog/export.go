package catalog

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"tally/internal/app/daymodel"
	"tally/internal/events"
	"tally/internal/export"
	"tally/internal/model"
	pcatalog "tally/internal/projections/catalog"
	pdays "tally/internal/projections/days"
	"tally/internal/projections/entries"
	"tally/internal/store"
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
	// Skipped are the days in range that are not approved.
	Skipped []model.LocalDate
	// AlreadyExported are approved days left out because an earlier export
	// by the same exporter covers them (unchanged since their approval).
	AlreadyExported []model.LocalDate
	// Reused is true when every approved day was already exported and the
	// artifact returned is the earlier one: nothing was written or appended.
	Reused bool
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
// day. Re-exporting is idempotent: days already exported by the same
// exporter since their last approval are not written again (and when that is
// every approved day, the earlier artifact is returned and nothing is
// appended). Reopening and re-approving a day makes it exportable again.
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
		version int64
		entries []export.ApprovedEntry
	}
	var todo []dayExport
	var latest priorExport
	for _, date := range dates {
		st, err := pdays.Load(ctx, s.DB, date)
		if err != nil {
			return ExportOutcome{}, err
		}
		if st.Status != model.DayApproved {
			out.Skipped = append(out.Skipped, date)
			continue
		}
		es, err := entries.ForDate(ctx, s.DB, date)
		if err != nil {
			return ExportOutcome{}, err
		}
		evs, err := s.Store.ReadStream(ctx, events.DayStream(date), 0)
		if err != nil {
			return ExportOutcome{}, err
		}
		out.Days = append(out.Days, date)
		if prior, done := lastExport(evs, exp.Name()); done {
			out.AlreadyExported = append(out.AlreadyExported, date)
			latest = prior
			continue
		}
		todo = append(todo, dayExport{date: date, version: st.Version, entries: resolve(es, cat)})
	}
	if len(out.Days) == 0 {
		return ExportOutcome{}, invalid("no approved days between %s and %s: approve a day first", from, to)
	}
	if len(todo) == 0 {
		out.Reused = true
		out.Artifact = filepath.Join(s.ExportDir, latest.artifact)
		out.EntryIDs = latest.entryIDs
		return out, nil
	}

	var all []export.ApprovedEntry
	for _, d := range todo {
		all = append(all, d.entries...)
	}
	slices.SortStableFunc(all, func(a, b export.ApprovedEntry) int { return a.Start.Compare(b.Start) })
	res, err := exp.Export(ctx, all, export.Options{From: from, To: to, Dir: s.ExportDir, Location: loc, Now: s.now()})
	if err != nil {
		return ExportOutcome{}, err
	}
	name := filepath.Base(res.Artifact)
	corr := newID()
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		drafts := make([]events.Draft, 0, len(todo))
		for _, d := range todo {
			ids := make([]string, len(d.entries))
			for i, e := range d.entries {
				ids[i] = e.ID
			}
			// The day must be as exported: a reopen since the read is a conflict.
			dr, err := s.draft(events.DayStream(d.date), events.ExportCompletedV1{Exporter: exp.Name(), EntryIDs: ids, Artifact: name}, d.version, corr)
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
	out.Artifact, out.EntryIDs = res.Artifact, res.EntryIDs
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

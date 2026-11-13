package catalog

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	pdays "github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/store"
)

// DayStatus is the approval state of a day after approve or reopen.
type DayStatus struct {
	Date          model.LocalDate
	Status        model.DayStatus
	ApprovedAt    *time.Time
	EntriesHash   string
	CorrelationID string
}

// ApproveDay approves date if entriesHash is still the digest of the day's
// entries ([daymodel.EntriesHash]); otherwise the client reviewed a stale
// day and the answer is a conflict. Approving locks the day (entry commands
// then return 423) until [Service.ReopenDay].
func (s *Service) ApproveDay(ctx context.Context, date model.LocalDate, entriesHash string) (DayStatus, error) {
	settings, err := s.Builder.Settings(ctx)
	if err != nil {
		return DayStatus{}, err
	}
	loc, err := daymodel.Zone(settings)
	if err != nil {
		return DayStatus{}, err
	}
	if today := model.DateOf(s.now().In(loc)); today.Before(date) {
		return DayStatus{}, invalid("%s is in the future (today is %s): a day can be approved once it has begun", date, today)
	}
	corr := newID()
	var out DayStatus
	envs, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		st, err := pdays.Load(ctx, tx.DB(), date)
		if err != nil {
			return nil, err
		}
		if st.Status == model.DayApproved {
			return nil, conflict("%s is already approved", date)
		}
		es, err := entries.ForDate(ctx, tx.DB(), date)
		if err != nil {
			return nil, err
		}
		cur := daymodel.EntriesHash(date, es)
		if cur != entriesHash {
			return nil, conflict("entries_hash is stale: the entries of %s changed since you reviewed them", date)
		}
		ids := make([]string, len(es))
		for i, e := range es {
			ids[i] = e.ID
		}
		d, err := s.draft(ctx, events.DayStream(date), events.DayApprovedV1{EntriesHash: cur, EntryIDs: ids}, events.ExpectAny, corr)
		out = DayStatus{Date: date, Status: model.DayApproved, EntriesHash: cur, CorrelationID: corr}
		return []events.Draft{d}, err
	})
	if err != nil {
		return DayStatus{}, err
	}
	at := envs[0].OccurredAt
	out.ApprovedAt = &at
	return out, nil
}

// ReopenDay reopens an approved day.
func (s *Service) ReopenDay(ctx context.Context, date model.LocalDate) (DayStatus, error) {
	corr := newID()
	var out DayStatus
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		st, err := pdays.Load(ctx, tx.DB(), date)
		if err != nil {
			return nil, err
		}
		if st.Status != model.DayApproved {
			return nil, conflict("%s is not approved", date)
		}
		es, err := entries.ForDate(ctx, tx.DB(), date)
		if err != nil {
			return nil, err
		}
		cur := daymodel.EntriesHash(date, es)
		d, err := s.draft(ctx, events.DayStream(date), events.DayReopenedV1{EntriesHash: cur}, events.ExpectAny, corr)
		out = DayStatus{Date: date, Status: model.DayOpen, EntriesHash: cur, CorrelationID: corr}
		return []events.Draft{d}, err
	})
	return out, err
}

// Week returns the totals of the seven days of w, Monday first, from each
// day's DayModel. Unresolved is [daymodel.Unresolved]: the gaps, the
// conflicts (needs_project included), the day's entries without a project
// and the low-confidence proposals the user still has to settle.
func (s *Service) Week(ctx context.Context, w model.ISOWeek) (model.WeekModel, error) {
	out := model.WeekModel{Week: w, Days: make([]model.WeekDay, 0, 7)}
	totals := map[string]*model.ProjectTotal{}
	mon := w.Monday()
	for i := 0; i < 7; i++ {
		date := mon.AddDays(i)
		dm, err := s.Builder.Day(ctx, date)
		if err != nil {
			return model.WeekModel{}, err
		}
		wd := model.WeekDay{Date: date, Status: dm.Status, EntrySeconds: dm.Totals.EntrySeconds,
			ByProject: append([]model.ProjectTotal{}, dm.Totals.ByProject...)}
		wd.Unresolved = daymodel.Unresolved(dm)
		out.Days = append(out.Days, wd)
		out.Totals.EntrySeconds += dm.Totals.EntrySeconds
		out.Totals.ProposedSeconds += dm.Totals.ProposedSeconds
		out.Totals.GapSeconds += dm.Totals.GapSeconds
		out.Totals.MarkedSeconds += dm.Totals.MarkedSeconds
		for _, p := range dm.Totals.ByProject {
			t := totals[p.ProjectID]
			if t == nil {
				t = &model.ProjectTotal{ProjectID: p.ProjectID}
				totals[p.ProjectID] = t
			}
			t.EntrySeconds += p.EntrySeconds
			t.ProposedSeconds += p.ProposedSeconds
			t.BillableSeconds += p.BillableSeconds
		}
	}
	out.Totals.ByProject = make([]model.ProjectTotal, 0, len(totals))
	for _, t := range totals {
		out.Totals.ByProject = append(out.Totals.ByProject, *t)
	}
	slices.SortFunc(out.Totals.ByProject, func(a, b model.ProjectTotal) int { return strings.Compare(a.ProjectID, b.ProjectID) })
	return out, nil
}

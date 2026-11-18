package days

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/store"
)

// zoneUnknownMessage is the problem detail when the timezone setting is
// "system" and the system zone has no IANA name.
const zoneUnknownMessage = "The system time zone has no IANA name. Set the timezone setting (for example America/Chicago) to compute days."

// getDay is the H0 handler (Phase 3): the DayModel from the projections and
// the engine, cached by inputs hash.
func (h *handlers) getDay(ctx context.Context, in *DateInput) (*DayOutput, error) {
	if h.d.Model == nil {
		return nil, apitypes.NotImplemented("getDay")
	}
	if in.Date.IsZero() {
		return nil, huma.Error400BadRequest("date is required")
	}
	dm, err := h.d.Model.Day(ctx, in.Date)
	if errors.Is(err, engine.ErrSystemZoneUnknown) {
		return nil, huma.NewError(http.StatusConflict, zoneUnknownMessage)
	}
	if err != nil {
		return nil, err
	}
	return &DayOutput{Body: dm}, nil
}

// command runs one day command and maps its result and errors.
func (h *handlers) command(op string, fn func(s *day.Service) (day.Result, error)) (*apitypes.CommandOutput, error) {
	if h.d.Commands == nil {
		return nil, apitypes.NotImplemented(op)
	}
	r, err := fn(h.d.Commands)
	if err != nil {
		return nil, problem(err)
	}
	hashes := make([]apitypes.DayHash, 0, len(r.Days))
	for _, d := range r.Days {
		hashes = append(hashes, apitypes.DayHash{Date: d.Date, InputsHash: d.InputsHash, EntriesHash: d.EntriesHash})
	}
	return &apitypes.CommandOutput{Body: apitypes.CommandResult{
		CorrelationID: r.CorrelationID, Entries: r.Entries, DeletedEntryIDs: r.DeletedEntryIDs,
		GapMarks: r.GapMarks, Dates: r.Dates, Days: hashes,
	}}, nil
}

// problem maps a command error onto an RFC 9457 problem with details the UI
// can act on.
func problem(err error) error {
	var (
		inv  *day.InvalidError
		nf   *day.NotFoundError
		lock *day.LockedError
		conf *day.ConflictError
		vc   *store.VersionConflictError
	)
	switch {
	case errors.As(err, &inv):
		loc := "body"
		if inv.Field != "" {
			loc = "body." + inv.Field
		}
		return huma.Error422UnprocessableEntity(inv.Message, &huma.ErrorDetail{Message: inv.Message, Location: loc})
	case errors.As(err, &nf):
		return huma.Error404NotFound(fmt.Sprintf("The %s %s does not exist (or was deleted).", nf.Kind, nf.ID))
	case errors.As(err, &lock):
		return huma.NewError(http.StatusLocked,
			fmt.Sprintf("%s is approved. Reopen the day to change it.", lock.Date),
			&huma.ErrorDetail{Message: "approved day", Location: "date", Value: lock.Date.String()})
	case errors.As(err, &conf):
		// The reason detail is always first, so a client can tell a stale
		// version (refetch and retry) from an undo that can never apply.
		details := []error{&huma.ErrorDetail{Message: string(conf.Reason), Location: "reason", Value: string(conf.Reason)}}
		for _, m := range conf.Versions {
			details = append(details, &huma.ErrorDetail{
				Message:  fmt.Sprintf("entry %s is at version %d, not %d", m.EntryID, m.Actual, m.Expected),
				Location: "body.expected_versions." + m.EntryID, Value: m.Actual,
			})
		}
		for _, s := range conf.Streams {
			details = append(details, &huma.ErrorDetail{Message: "changed since", Location: "stream", Value: s})
		}
		msg := conf.Message
		if msg != "" {
			msg = strings.ToUpper(msg[:1]) + msg[1:] + "."
		}
		return huma.NewError(http.StatusConflict, msg, details...)
	case errors.As(err, &vc):
		return huma.NewError(http.StatusConflict,
			fmt.Sprintf("%s changed since you loaded it (version %d, not %d); refetch the day and try again.", vc.Stream, vc.Actual, vc.Expected),
			&huma.ErrorDetail{Message: string(day.ConflictVersion), Location: "reason", Value: string(day.ConflictVersion)},
			&huma.ErrorDetail{Message: "stale version", Location: "stream", Value: vc.Stream})
	case errors.Is(err, engine.ErrSystemZoneUnknown):
		return huma.NewError(http.StatusConflict, zoneUnknownMessage)
	}
	return err
}

// expectedVersion picks the body's expected_version or If-Match ("5",
// "\"5\"" or W/"5"). Both may be sent only when they agree (else 400).
func expectedVersion(body *int64, ifMatch string) (int64, error) {
	v := strings.TrimSpace(ifMatch)
	if v == "" {
		if body != nil {
			return *body, nil
		}
		return 0, nil
	}
	v = strings.Trim(strings.TrimPrefix(v, "W/"), `"`)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, huma.Error400BadRequest("If-Match must be an entry version, for example \"3\"")
	}
	if body != nil && *body != n {
		return 0, huma.Error400BadRequest(fmt.Sprintf("expected_version %d and If-Match %d disagree; send one of them", *body, n))
	}
	return n, nil
}

func (h *handlers) createEntry(ctx context.Context, in *CreateEntryInput) (*apitypes.CommandOutput, error) {
	b := in.Body
	return h.command("createEntry", func(s *day.Service) (day.Result, error) {
		return s.Create(ctx, day.NewEntry{Start: b.Start, End: b.End, ProjectID: b.ProjectID, TaskID: b.TaskID,
			Description: b.Description, Billable: b.Billable, Origin: b.Origin})
	})
}

func (h *handlers) patchEntry(ctx context.Context, in *PatchEntryInput) (*apitypes.CommandOutput, error) {
	v, err := expectedVersion(in.Body.ExpectedVersion, in.IfMatch)
	if err != nil {
		return nil, err
	}
	b := in.Body
	return h.command("patchEntry", func(s *day.Service) (day.Result, error) {
		return s.Patch(ctx, in.ID, day.Patch{ExpectedVersion: v, Start: b.Start, End: b.End,
			ProjectID: b.ProjectID.ptr(), TaskID: b.TaskID.ptr(), Description: b.Description, Billable: b.Billable})
	})
}

func (h *handlers) deleteEntry(ctx context.Context, in *DeleteEntryInput) (*apitypes.CommandOutput, error) {
	var q *int64
	if in.ExpectedVersion != 0 {
		q = &in.ExpectedVersion
	}
	v, err := expectedVersion(q, in.IfMatch)
	if err != nil {
		return nil, err
	}
	return h.command("deleteEntry", func(s *day.Service) (day.Result, error) {
		r, err := s.Delete(ctx, []string{in.ID}, map[string]int64{in.ID: v})
		var inv *day.InvalidError
		if errors.As(err, &inv) && strings.HasPrefix(inv.Field, "expected_versions.") {
			err = &day.InvalidError{Field: "expected_version", Message: "expected_version (or If-Match) is required"}
		}
		return r, err
	})
}

func (h *handlers) deleteEntries(ctx context.Context, in *DeleteEntriesInput) (*apitypes.CommandOutput, error) {
	return h.command("deleteEntries", func(s *day.Service) (day.Result, error) {
		return s.Delete(ctx, in.Body.EntryIDs, in.Body.ExpectedVersions)
	})
}

func (h *handlers) splitEntry(ctx context.Context, in *SplitEntryInput) (*apitypes.CommandOutput, error) {
	v, err := expectedVersion(in.Body.ExpectedVersion, in.IfMatch)
	if err != nil {
		return nil, err
	}
	return h.command("splitEntry", func(s *day.Service) (day.Result, error) {
		return s.Split(ctx, in.ID, v, in.Body.At)
	})
}

func (h *handlers) mergeEntries(ctx context.Context, in *MergeEntriesInput) (*apitypes.CommandOutput, error) {
	return h.command("mergeEntries", func(s *day.Service) (day.Result, error) {
		return s.Merge(ctx, in.Body.EntryIDs, in.Body.ExpectedVersions)
	})
}

func (h *handlers) shiftEntries(ctx context.Context, in *ShiftEntriesInput) (*apitypes.CommandOutput, error) {
	return h.command("shiftEntries", func(s *day.Service) (day.Result, error) {
		return s.Shift(ctx, in.Body.EntryIDs, time.Duration(in.Body.DeltaSeconds)*time.Second, in.Body.ExpectedVersions)
	})
}

func (h *handlers) snapEntries(ctx context.Context, in *SnapEntriesInput) (*apitypes.CommandOutput, error) {
	return h.command("snapEntries", func(s *day.Service) (day.Result, error) {
		return s.Snap(ctx, in.Body.EntryIDs, in.Body.GridMinutes, in.Body.ExpectedVersions)
	})
}

func (h *handlers) acceptProposals(ctx context.Context, in *AcceptProposalsInput) (*apitypes.CommandOutput, error) {
	return h.command("acceptProposals", func(s *day.Service) (day.Result, error) {
		return s.Accept(ctx, in.Date, in.Body.ProposalIDs, in.Body.All, in.Body.InputsHash)
	})
}

func (h *handlers) dismissProposals(ctx context.Context, in *ProposalIDsInput) (*apitypes.CommandOutput, error) {
	return h.command("dismissProposals", func(s *day.Service) (day.Result, error) {
		return s.Dismiss(ctx, in.Date, in.Body.ProposalIDs)
	})
}

func (h *handlers) undismissProposals(ctx context.Context, in *ProposalIDsInput) (*apitypes.CommandOutput, error) {
	return h.command("undismissProposals", func(s *day.Service) (day.Result, error) {
		return s.Undismiss(ctx, in.Date, in.Body.ProposalIDs)
	})
}

func (h *handlers) ignoreConflict(ctx context.Context, in *ConflictInput) (*apitypes.CommandOutput, error) {
	return h.command("ignoreConflict", func(s *day.Service) (day.Result, error) {
		return s.IgnoreConflict(ctx, in.Date, in.ID)
	})
}

func (h *handlers) unignoreConflict(ctx context.Context, in *ConflictInput) (*apitypes.CommandOutput, error) {
	return h.command("unignoreConflict", func(s *day.Service) (day.Result, error) {
		return s.UnignoreConflict(ctx, in.Date, in.ID)
	})
}

func (h *handlers) resolveConflict(ctx context.Context, in *ResolveConflictInput) (*apitypes.CommandOutput, error) {
	return h.command("resolveConflict", func(s *day.Service) (day.Result, error) {
		return s.ResolveConflict(ctx, in.Date, in.ID, day.Resolution{
			Kind: in.Body.Resolution, EntryID: in.Body.EntryID,
			CandidateID: in.Body.CandidateID, CandidateIDs: in.Body.CandidateIDs,
			Key: in.Body.Key, RuleID: in.Body.RuleID,
		})
	})
}

func (h *handlers) markGap(ctx context.Context, in *MarkGapInput) (*apitypes.CommandOutput, error) {
	b := in.Body
	return h.command("markGap", func(s *day.Service) (day.Result, error) {
		return s.MarkGap(ctx, b.Date, b.Start, b.End, b.Kind)
	})
}

func (h *handlers) unmarkGap(ctx context.Context, in *UnmarkGapInput) (*apitypes.CommandOutput, error) {
	return h.command("unmarkGap", func(s *day.Service) (day.Result, error) {
		return s.UnmarkGap(ctx, in.GapID)
	})
}

func (h *handlers) undo(ctx context.Context, in *CorrelationInput) (*apitypes.CommandOutput, error) {
	return h.command("undo", func(s *day.Service) (day.Result, error) {
		return s.Undo(ctx, in.Body.CorrelationID)
	})
}

func (h *handlers) redo(ctx context.Context, in *CorrelationInput) (*apitypes.CommandOutput, error) {
	return h.command("redo", func(s *day.Service) (day.Result, error) {
		return s.Redo(ctx, in.Body.CorrelationID)
	})
}

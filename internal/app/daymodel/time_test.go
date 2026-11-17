package daymodel_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/model"
)

// Phase 5 time correctness (WP P5-time): review_time on DST days and in
// odd zones, the clock jumping, and hook turns that cross local midnight
// read back from the projections.

// TestReadyForReviewTimes: review_time is a wall-clock time of the settings
// zone on the day. Inside a spring-forward gap it falls at the end of the
// gap, in a repeated hour at its first occurrence. ReadyForReview is a pure
// function of the clock, so a clock that jumps forward (sleep/wake) or back
// flips it accordingly, with no state to repair.
func TestReadyForReviewTimes(t *testing.T) {
	cases := []struct {
		zone, date, review, at string // at: the instant review_time maps to
	}{
		{"America/Chicago", "2026-03-08", "02:30", "2026-03-08T08:00:00Z"}, // skipped: 03:00 CDT
		{"America/Chicago", "2026-03-08", "17:30", "2026-03-08T22:30:00Z"},
		{"America/Chicago", "2026-11-01", "01:30", "2026-11-01T06:30:00Z"}, // repeated: the CDT one
		{"Europe/London", "2026-03-29", "01:15", "2026-03-29T01:00:00Z"},
		{"Australia/Lord_Howe", "2026-10-04", "02:15", "2026-10-03T15:30:00Z"},
		{"Australia/Lord_Howe", "2026-04-05", "01:45", "2026-04-04T14:45:00Z"},
		{"Asia/Kolkata", "2026-11-03", "17:30", "2026-11-03T12:00:00Z"},
		{"Asia/Kathmandu", "2026-11-03", "17:30", "2026-11-03T11:45:00Z"},
		{"Australia/Eucla", "2026-11-03", "17:30", "2026-11-03T08:45:00Z"},
		{"Pacific/Kiritimati", "2026-11-03", "17:30", "2026-11-03T03:30:00Z"},
		{"Etc/GMT+12", "2026-11-03", "17:30", "2026-11-04T05:30:00Z"},
		{"America/Santiago", "2026-09-06", "00:00", "2026-09-06T04:00:00Z"}, // midnight skipped
		{"UTC", "2028-02-29", "23:59", "2028-02-29T23:59:00Z"},
	}
	for _, c := range cases {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		s := model.DefaultSettings(model.UpdateSourceOff)
		s.ReviewTime = model.ClockTime(c.review)
		d := model.MustParseLocalDate(c.date)
		at, _ := time.Parse(time.RFC3339, c.at)
		for _, x := range []struct {
			now  time.Time
			want bool
		}{
			{at.Add(-time.Second), false},
			{at, true},
			{at.Add(time.Hour), true},
			{at.Add(-36 * time.Hour), false}, // the clock jumped back a day and a half
			{at.Add(30 * 24 * time.Hour), true},
		} {
			if got := daymodel.ReadyForReview(d, loc, s, x.now); got != x.want {
				t.Errorf("%s %s review %s at %v: %v, want %v", c.zone, c.date, c.review, x.now, got, x.want)
			}
		}
	}
}

// TestReadyForReviewFollowsClockJumps: Builder.Day re-reads its clock on
// every call, so the flag follows a clock that jumps over review_time and
// back without a cache refresh.
func TestReadyForReviewFollowsClockJumps(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, "single-repo"))
	if err != nil {
		t.Fatal(err)
	}
	d := load(t, sc)
	loc, _ := sc.Zone()
	review := time.Date(sc.Date.Year, sc.Date.Month, sc.Date.Day, 17, 30, 0, 0, loc)
	now := review.Add(-time.Minute)
	b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff, Now: func() time.Time { return now }}
	ctx := context.Background()
	for _, step := range []struct {
		now  time.Time
		want bool
	}{{review.Add(-time.Minute), false}, {review.Add(8 * time.Hour), true}, {review.Add(-2 * time.Hour), false}, {review, true}} {
		now = step.now
		dm, err := b.Day(ctx, sc.Date)
		if err != nil {
			t.Fatal(err)
		}
		if dm.ReadyForReview != step.want {
			t.Errorf("at %v: ready %v, want %v", now, dm.ReadyForReview, step.want)
		}
	}
}

// TestHookTurnsAcrossMidnight: in the midnight-spanning scenario, ingested
// through the spool and the turns projection, a turn that starts before
// local midnight and ends after it shows on both days, its blocks meeting
// exactly at midnight, and no block leaves its day.
func TestHookTurnsAcrossMidnight(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, "midnight-spanning"))
	if err != nil {
		t.Fatal(err)
	}
	d := load(t, sc)
	b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff, Now: time.Now}
	ctx := context.Background()
	type edge struct{ first, last time.Time }
	per := map[model.LocalDate]map[string]edge{} // date → prompt → its blocks' extent
	var dms []model.DayModel
	for _, date := range []model.LocalDate{sc.Date.AddDays(-1), sc.Date, sc.Date.AddDays(1)} {
		dm, err := b.Day(ctx, date)
		if err != nil {
			t.Fatal(err)
		}
		dms = append(dms, dm)
		per[date] = map[string]edge{}
		for _, ln := range dm.Lanes.Agents {
			for _, blk := range ln.Blocks {
				if blk.Start.Before(dm.Start) || blk.End.After(dm.End) || !blk.Start.Before(blk.End) {
					t.Errorf("%s: block %v–%v outside [%v, %v)", date, blk.Start, blk.End, dm.Start, dm.End)
				}
				if blk.Kind != model.ActivityTurn {
					continue
				}
				e, ok := per[date][blk.PromptID]
				if !ok || blk.Start.Before(e.first) {
					e.first = blk.Start
				}
				if !ok || blk.End.After(e.last) {
					e.last = blk.End
				}
				per[date][blk.PromptID] = e
			}
		}
		for _, p := range dm.Proposals {
			if p.Start.Before(dm.Start) || p.End.After(dm.End) {
				t.Errorf("%s: proposal %v–%v leaves the day", date, p.Start, p.End)
			}
		}
	}
	crossings := 0
	for i := 0; i+1 < len(dms); i++ {
		a, b := dms[i], dms[i+1]
		if !a.End.Equal(b.Start) {
			t.Fatalf("%s ends at %v, %s starts at %v", a.Date, a.End, b.Date, b.Start)
		}
		for pid, ea := range per[a.Date] {
			eb, ok := per[b.Date][pid]
			if !ok {
				continue
			}
			crossings++
			if !ea.last.Equal(a.End) || !eb.first.Equal(b.Start) {
				t.Errorf("turn %s: %s ends at %v, %s resumes at %v; both must meet at midnight %v", pid, a.Date, ea.last, b.Date, eb.first, a.End)
			}
		}
	}
	if crossings < 2 {
		t.Fatalf("test premise: the scenario has two turns across midnight, found %d", crossings)
	}
}

// TestLiveIgnoresFactsStampedAfterNow: hook facts whose timestamps lie
// ahead of the daemon's clock (a skewed hook clock, or the daemon's clock
// jumping back) do not open sessions or turns yet; once the clock reaches
// them they do, and a turn whose Stop is still in the future stays current.
func TestLiveIgnoresFactsStampedAfterNow(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, "single-repo"))
	if err != nil {
		t.Fatal(err)
	}
	d := load(t, sc)
	first := sc.Inputs.Turns[0]
	if first.EndedAt == nil {
		t.Fatal("test premise: the first turn has a Stop")
	}
	var now time.Time
	b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff, Now: func() time.Time { return now }}
	ctx := context.Background()

	now = first.PromptAt.Add(-time.Hour) // before anything happened
	lm, err := b.Live(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(lm.Sessions) != 0 {
		t.Fatalf("sessions from the future: %+v", lm.Sessions)
	}
	now = first.PromptAt.Add(first.EndedAt.Sub(first.PromptAt) / 2) // inside the first turn
	if lm, err = b.Live(ctx, d); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range lm.Sessions {
		if s.SessionID == first.SessionID {
			found = s.CurrentTurn != nil && s.CurrentTurn.PromptID == first.PromptID
		}
		if s.Agent != model.AgentClaude {
			t.Errorf("session %s: agent %q, want claude", s.SessionID, s.Agent)
		}
	}
	if !found {
		t.Fatalf("mid-turn: the turn whose Stop is still ahead must be current: %+v", lm.Sessions)
	}
}

// TestLiveCodexSessions: Codex sessions are listed with agent codex, the
// newest line's kind and the newest root-thread cwd; a turn is current from
// its turn_started until its turn_completed or turn_aborted.
func TestLiveCodexSessions(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, "codex-alone"))
	if err != nil {
		t.Fatal(err)
	}
	d := load(t, sc)
	ts := sc.Inputs.Turns // tui turns 1–3, then the exec session's turn
	if len(ts) != 4 || ts[1].EndKind != model.TurnEndInterrupted {
		t.Fatalf("test premise: %+v", ts)
	}
	var now time.Time
	b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff, Now: func() time.Time { return now }}
	ctx := context.Background()
	live := func() map[string]model.LiveSession {
		t.Helper()
		lm, err := b.Live(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]model.LiveSession{}
		for _, s := range lm.Sessions {
			out[s.SessionID] = s
		}
		return out
	}

	now = ts[1].PromptAt.Add(5 * time.Minute) // inside the interrupted turn
	ss := live()
	tui, ok := ss[ts[1].SessionID]
	if len(ss) != 1 || !ok || tui.Agent != model.AgentCodex || tui.CurrentTurn == nil || tui.CurrentTurn.PromptID != ts[1].PromptID ||
		tui.Surface != "codex-tui" || !tui.Attended || tui.LastHookEvent == "" || tui.Cwd != "/Users/me/src/acme-web" ||
		tui.RepoName != "acme-web" || tui.Branch != "main" {
		t.Fatalf("mid-turn: %+v", ss)
	}
	now = ts[1].EndedAt.Add(time.Minute) // after turn_aborted: no current turn
	if s := live()[ts[1].SessionID]; s.CurrentTurn != nil {
		t.Fatalf("after the abort: %+v", s.CurrentTurn)
	}
	now = ts[3].PromptAt.Add(time.Minute) // the exec session's turn
	ex, ok := live()[ts[3].SessionID]
	if !ok || ex.Agent != model.AgentCodex || ex.Attended || ex.Surface != "codex_exec" || ex.CurrentTurn == nil || ex.Cwd != "/Users/me/notes" {
		t.Fatalf("exec session: %+v", ex)
	}
}

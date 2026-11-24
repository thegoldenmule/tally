package engine

import (
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// Fixture helpers. Times are full RFC 3339 UTC instants.

func ts3(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func meeting(key, title, start, end string, mod func(*model.CalendarOccurrence)) model.CalendarOccurrence {
	m := model.CalendarOccurrence{
		OccurrenceKey: key + "@example.com/" + start, SourceID: "01KAZ7M3R5QW8V2N4T6Y9B1C3D",
		Start: ts3(start), End: ts3(end), Title: title, Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted,
		Transparency: model.Opaque, Organizer: "lead@example.com", AttendeeCount: 4,
		MeetingURL: "https://meet.example.com/" + key,
	}
	if mod != nil {
		mod(&m)
	}
	m.Hash = hashParts("fixture-meeting", m.OccurrenceKey, m.Title, string(m.Status), string(m.MyRSVP), string(m.Transparency))
	return m
}

func entry(seed, date, start, end, project, task, desc string, billable bool) model.Entry {
	return model.Entry{ID: fixID("entry/" + seed), Version: 1, Date: model.MustParseLocalDate(date), Start: ts3(start), End: ts3(end),
		ProjectID: project, TaskID: task, Description: desc, Billable: billable, Origin: model.OriginUser}
}

func gapMark(seed, date, start, end string, kind model.GapKind) model.GapMark {
	return model.GapMark{GapID: fixID("gap/" + seed), Date: model.MustParseLocalDate(date), Start: ts3(start), End: ts3(end), Kind: kind}
}

func rule(seed string, prio int, kind model.RuleMatchKind, value, project, task string) model.Rule {
	return model.Rule{ID: fixID("rule/" + seed), Priority: prio, Enabled: true,
		Match: model.RuleMatch{Kind: kind, Value: value}, Then: model.RuleThen{ProjectID: project, TaskID: task}}
}

func apiRule(seed string) model.Rule {
	return rule(seed+"/api", 100, model.MatchRepo, model.RepoIDForRoot(apiRoot), "prj-acme-api", "tsk-acme-api-dev")
}

func webRule(seed string) model.Rule {
	return rule(seed+"/web", 100, model.MatchRepo, model.RepoIDForRoot(webRoot), "prj-acme-web", "")
}

func commit(root, at, subject string, files ...string) model.Commit {
	return model.Commit{RepoID: model.RepoIDForRoot(root), SHA: hashParts("fixture-commit", root, at, subject)[:32] + "00000000",
		AuthorTime: ts3(at), CommitterTime: ts3(at), Subject: subject, FilesChanged: files, AuthorEmail: "me@example.com"}
}

func boolPtr(b bool) *bool { return &b }

// plus adds minutes to an "HH:MM:SS" time of day.
func plus(hms string, minutes int) string {
	t, err := time.Parse("15:04:05", hms)
	if err != nil {
		panic(err)
	}
	return t.Add(time.Duration(minutes) * time.Minute).Format("15:04:05")
}

// fixtureSpecs are the WP C day scenarios (see fixturegen_test.go).
func fixtureSpecs() []genSpec {
	ct := "America/Chicago"
	return []genSpec{
		{
			name: "agent-worktree", date: "2026-11-03", tz: ct,
			desc: "A Claude turn in acme-api and a Codex turn in its agent worktree share the parent lane and repo rule. The Codex blocks retain their checkout path. The parent’s commit appears as a day marker while the Codex proposal cites its own checkout’s evidence.",
			events: func(b *builder) {
				a := b.session("main", apiRoot, false)
				b.at("15:00:00").start(a, "startup")
				b.at("15:02:00").prompt(a)
				b.at("15:15:00").stop(a)
				x := b.codexSession("worktree", worktreeRoot+"/ui", "codex-tui")
				b.at("15:30:00").codexStart(x)
				b.at("15:31:00").codexTurn(x)
				b.at("15:31:01").codexPrompt(x)
				b.at("15:48:00").codexDone(x)
			},
			extra: extraFile{Rules: []model.Rule{apiRule("worktree")},
				Commits: []model.Commit{commit(apiRoot, "2026-11-03T15:42:00Z", "Show the branch in popovers", "ui/popover.tsx")}},
		},
		{
			name: "client-precedence", date: "2026-11-03", tz: ct,
			desc:     "Two minutes of trex-pilot client attention interrupt School drop-off. The remaining 28 minutes go to OCI Internal. Internal coding during Mastercard DSU leaves the full meeting with Mastercard.",
			settings: map[string]any{"lead_in": "0s", "tail_after_stop": "0s"},
			events: func(b *builder) {
				c := b.session("internal", apiRoot, false)
				b.at("15:00:00").start(c, "startup")
				b.at("15:02:00").prompt(c)
				b.at("15:14:00").stop(c)
				b.at("16:32:00").prompt(c)
				b.at("16:45:00").stop(c)
				b.at("16:46:00").end(c, "prompt_input_exit")
				x := b.codexSession("client", trexRoot, "codex-tui")
				b.at("15:06:00").codexStart(x)
				b.at("15:07:00").codexTurn(x)
				b.at("15:07:00").codexPrompt(x)
				b.at("15:09:00").codexDone(x)
				w := b.codexSession("internal-web", webRoot, "codex-tui")
				b.at("16:37:00").codexStart(w)
				b.at("16:38:00").codexTurn(w)
				b.at("16:38:00").codexPrompt(w)
				b.at("16:40:00").codexDone(w)
			},
			extra: extraFile{
				Catalog: model.Catalog{
					Clients: []model.Client{{ID: "cli-mc", Code: "MC", Name: "Mastercard"}},
					Projects: []model.Project{
						{ID: "prj-mc", ClientID: "cli-mc", Code: "MC", Name: "Mastercard", BillableDefault: true},
						{ID: "prj-oci", Code: "OCI", Name: "OCI Internal"},
					}, Tasks: []model.Task{},
				},
				Rules: []model.Rule{
					rule("client/trex", 100, model.MatchRepo, model.RepoIDForRoot(trexRoot), "prj-mc", ""),
					rule("client/internal", 100, model.MatchRepo, model.RepoIDForRoot(apiRoot), "prj-oci", ""),
					rule("client/internal-web", 100, model.MatchRepo, model.RepoIDForRoot(webRoot), "prj-oci", ""),
					rule("client/drop", 100, model.MatchCalendarTitleRegex, "School drop-off", "prj-oci", ""),
					rule("client/dsu", 100, model.MatchCalendarTitleRegex, "Mastercard DSU", "prj-mc", ""),
				},
				Meetings: []model.CalendarOccurrence{
					meeting("school", "School drop-off", "2026-11-03T15:00:00Z", "2026-11-03T15:30:00Z", nil),
					meeting("dsu", "Mastercard DSU", "2026-11-03T16:30:00Z", "2026-11-03T17:00:00Z", nil),
				},
			},
		},
		{
			name: "dst-spring-forward", date: "2026-03-08", tz: ct,
			desc:     "Sunday 2026-03-08 in America/Chicago, a 23-hour day: 02:00 CST jumps to 03:00 CDT. A night session works across the jump with 30-minute cells; the cell from 01:30 CST to 03:00 CDT is 30 real minutes because 02:00 and 02:30 do not exist. Sunday work hours 00:00–04:00.",
			settings: map[string]any{"grid_minutes": 30, "work_hours": map[string]any{"sun": []any{map[string]any{"start": "00:00", "end": "04:00"}}}},
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("07:25:00").start(a, "startup")
				b.at("07:30:00").prompt(a)
				b.at("07:35:10").tool(a, apiRoot+"/main.go")
				b.at("07:50:20").tool(a, apiRoot+"/schedule.go")
				b.at("07:55:00").stop(a)
				b.at("08:05:00").prompt(a)
				b.at("08:15:30").tool(a, "")
				b.at("08:20:00").stop(a)
				b.at("08:30:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("spring")},
				Commits: []model.Commit{commit(apiRoot, "2026-03-08T08:18:00Z", "ABC-123: skip nonexistent wall times", "schedule.go")}},
		},
		{
			name: "dst-fall-back", date: "2026-11-01", tz: ct,
			desc:     "Sunday 2026-11-01 in America/Chicago, a 25-hour day: 01:00–02:00 happens twice (CDT, then CST). A session works across the repeated hour with 15-minute cells, so 01:45 CDT is followed by 01:00 CST. Sunday work hours 00:00–04:00.",
			settings: map[string]any{"work_hours": map[string]any{"sun": []any{map[string]any{"start": "00:00", "end": "04:00"}}}},
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("06:30:00").start(a, "startup")
				b.at("06:40:00").prompt(a)
				b.at("06:50:00").tool(a, apiRoot+"/clock.go")
				b.at("07:05:00").tool(a, apiRoot+"/clock_test.go")
				b.at("07:10:00").stop(a)
				b.at("07:15:00").prompt(a)
				b.at("07:30:00").tool(a, "")
				b.at("07:35:00").stop(a)
				b.at("07:50:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("fall")},
				Commits: []model.Commit{commit(apiRoot, "2026-11-01T07:33:00Z", "ABC-123: handle the repeated hour", "clock.go", "clock_test.go")}},
		},
		{
			name: "midnight-spanning", date: "2026-11-03", tz: ct,
			desc: "Tuesday 2026-11-03 (America/Chicago, day = 06:00Z–06:00Z). Work that started at 23:42 the evening before runs past midnight (only 00:00–00:28 belongs to this day), work that starts at 23:20 tonight runs past the end of the day (its proposal ends exactly at midnight), and a mid-morning turn. An entry of the previous day (22:00–24:00 on 11-02) is in the inputs but not in this day's model.",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("2026-11-03T05:35:00Z").start(a, "startup")
				b.at("2026-11-03T05:42:00Z").prompt(a)
				b.at("2026-11-03T05:50:00Z").tool(a, apiRoot+"/release.go")
				b.at("2026-11-03T06:00:00Z").tool(a, "")
				b.at("2026-11-03T06:10:00Z").stop(a)
				b.at("2026-11-03T06:14:00Z").prompt(a)
				b.at("2026-11-03T06:18:00Z").tool(a, apiRoot+"/release_test.go")
				b.at("2026-11-03T06:25:00Z").stop(a)
				b.at("2026-11-03T06:30:00Z").end(a, "prompt_input_exit")
				c := b.session("c", apiRoot, false)
				b.at("2026-11-03T15:00:00Z").start(c, "startup")
				b.at("2026-11-03T15:05:00Z").prompt(c)
				b.at("2026-11-03T15:20:00Z").tool(c, apiRoot+"/notes.go")
				b.at("2026-11-03T15:30:00Z").stop(c)
				b.at("2026-11-03T15:45:00Z").end(c, "prompt_input_exit")
				d := b.session("d", apiRoot, false)
				b.at("2026-11-04T05:15:00Z").start(d, "startup")
				b.at("2026-11-04T05:20:00Z").prompt(d)
				b.at("2026-11-04T05:35:00Z").tool(d, apiRoot+"/hotfix.go")
				b.at("2026-11-04T05:45:00Z").stop(d)
				b.at("2026-11-04T05:50:00Z").prompt(d)
				b.at("2026-11-04T06:00:00Z").tool(d, "")
				b.at("2026-11-04T06:15:00Z").stop(d)
				b.at("2026-11-04T06:25:00Z").end(d, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("midnight")},
				Entries: []model.Entry{entry("midnight/prev", "2026-11-02", "2026-11-03T04:00:00Z", "2026-11-03T06:00:00Z", "prj-acme-api", "tsk-acme-api-dev", "Release night", true)}},
		},
		{
			name: "missing-stop-fallbacks", date: "2026-11-03", tz: ct,
			desc: "Four interrupted turns (no Stop), one per turn-close fallback, each the earliest candidate: closed by the next prompt (Esc, then a new prompt 30 s after the last tool), by SessionEnd (Ctrl-C 20 s after the last tool), by idle_prompt − 60 s (70 s after the last tool), and by the last heartbeat + 1 min (the next prompt comes 25 minutes later).",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("14:58:00").start(a, "startup")
				b.at("15:00:00").prompt(a)
				b.at("15:04:00").tool(a, apiRoot+"/cache.go")
				b.at("15:08:00").tool(a, apiRoot+"/cache.go")
				b.at("15:08:30").prompt(a)
				b.at("15:12:00").tool(a, apiRoot+"/cache_test.go")
				b.at("15:15:00").stop(a)
				b.at("15:16:00").end(a, "prompt_input_exit")
				w := b.session("b", webRoot, false)
				b.at("15:58:00").start(w, "startup")
				b.at("16:00:00").prompt(w)
				b.at("16:05:00").tool(w, webRoot+"/src/Cart.tsx")
				b.at("16:10:00").tool(w, "")
				b.at("16:10:20").end(w, "other")
				c := b.session("c", apiRoot, false)
				b.at("16:58:00").start(c, "startup")
				b.at("17:00:00").prompt(c)
				b.at("17:06:00").tool(c, apiRoot+"/limits.go")
				b.at("17:12:00").tool(c, "")
				b.at("17:13:10").idle(c)
				b.at("17:40:00").end(c, "prompt_input_exit")
				d := b.session("d", webRoot, false)
				b.at("18:58:00").start(d, "startup")
				b.at("19:00:00").prompt(d)
				b.at("19:05:00").tool(d, webRoot+"/src/Checkout.tsx")
				b.at("19:09:30").tool(d, "")
				b.at("19:35:00").prompt(d)
				b.at("19:40:00").tool(d, webRoot+"/src/Checkout.tsx")
				b.at("19:45:00").stop(d)
				b.at("19:50:00").end(d, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("fallbacks"), webRule("fallbacks")}},
		},
		{
			name: "unattended-cap", date: "2026-11-03", tz: ct,
			desc: "max_unattended_turn = 30m caps two turns: a 55-minute agentic turn that does end with a Stop (with a subagent), and an interrupted turn whose heartbeats run for 35 minutes. In between, a turn ends with StopFailure after a PostToolUseFailure. The stopped turn has 10-minute gaps and the interrupted turn has no recorded end. Both carry a cap marker.",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("14:55:00").start(a, "startup")
				b.at("15:00:00").prompt(a)
				b.at("15:05:00").tool(a, apiRoot+"/migrate.go")
				b.at("15:10:00").subagent(a, false)
				b.at("15:15:00").subagent(a, true)
				b.at("15:20:00").tool(a, apiRoot+"/migrate_test.go")
				b.at("15:30:00").tool(a, "")
				b.at("15:40:00").tool(a, "")
				b.at("15:50:00").tool(a, apiRoot+"/migrate.go")
				b.at("15:55:00").stop(a)
				b.at("16:00:00").prompt(a)
				b.at("16:05:00").tool(a, apiRoot+"/schema.sql")
				b.at("16:07:00").toolFailure(a)
				b.at("16:10:00").stopFailure(a)
				b.at("16:30:00").prompt(a)
				b.at("16:35:00").tool(a, apiRoot+"/backfill.go")
				b.at("16:45:00").tool(a, "")
				b.at("16:55:00").tool(a, "")
				b.at("17:05:00").tool(a, apiRoot+"/backfill.go")
				b.at("17:20:00").prompt(a)
				b.at("17:30:00").stop(a)
				b.at("17:35:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("cap")}},
		},
		{
			name: "tentative-not-counted", date: "2026-11-03", tz: ct,
			desc:     "count_tentative = false: a meeting with STATUS:TENTATIVE and one the user answered tentatively are not counted, so Claude keeps that time; an accepted meeting the user organizes is counted and mapped by a calendar_organizer rule; the user prompted during it (multitasking).",
			settings: map[string]any{"count_tentative": false},
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("15:50:00").start(a, "startup")
				b.at("15:55:00").prompt(a)
				b.at("16:05:00").tool(a, apiRoot+"/search.go")
				b.at("16:20:00").tool(a, "")
				b.at("16:24:00").stop(a)
				b.at("16:30:00").prompt(a)
				b.at("16:45:00").tool(a, apiRoot+"/search_test.go")
				b.at("16:55:00").stop(a)
				b.at("17:10:00").prompt(a)
				b.at("17:15:00").stop(a)
				b.at("17:20:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{
				Rules: []model.Rule{apiRule("tentative"), rule("tentative/organizer", 200, model.MatchCalendarOrganizer, "Me@Example.com", "prj-acme-web", "")},
				Meetings: []model.CalendarOccurrence{
					meeting("design-review-5e1a", "Design review", "2026-11-03T16:00:00Z", "2026-11-03T16:30:00Z", func(m *model.CalendarOccurrence) { m.Status = model.MeetingTentative }),
					meeting("planning-poker-77b0", "Planning poker", "2026-11-03T16:30:00Z", "2026-11-03T17:00:00Z", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPTentative }),
					meeting("client-sync-c4d2", "Client sync", "2026-11-03T17:00:00Z", "2026-11-03T17:30:00Z", func(m *model.CalendarOccurrence) {
						m.OrganizerIsMe, m.Organizer = true, "me@example.com"
					}),
				},
			},
		},
		{
			name: "declined-and-free", date: "2026-11-03", tz: ct,
			desc: "Meetings that do not count as busy time while Claude work goes on: declined, transparent (free), cancelled, an unanswered invitation (needs_action) and an accepted all-day event. Claude keeps all of that time; no multitasking conflicts.",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("15:20:00").start(a, "startup")
				for _, t := range [][2]string{{"15:25:00", "15:52:00"}, {"16:00:00", "16:28:00"}, {"17:00:00", "17:25:00"}, {"17:30:00", "17:55:00"}, {"18:30:00", "18:58:00"}, {"19:02:00", "19:28:00"}} {
					b.at(t[0]).prompt(a)
					b.at(plus(t[0], 6)).tool(a, apiRoot+"/orders.go")
					b.at(t[1]).stop(a)
				}
				b.at("19:35:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{
				Rules: []model.Rule{apiRule("declined")},
				Meetings: []model.CalendarOccurrence{
					meeting("arch-sync-3a90", "Architecture sync", "2026-11-03T15:30:00Z", "2026-11-03T16:30:00Z", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPDeclined }),
					meeting("focus-time-1b2c", "Focus time", "2026-11-03T17:00:00Z", "2026-11-03T18:00:00Z", func(m *model.CalendarOccurrence) { m.Transparency = model.Transparent }),
					meeting("vendor-demo-8d7e", "Vendor demo", "2026-11-03T18:30:00Z", "2026-11-03T19:00:00Z", func(m *model.CalendarOccurrence) { m.Status = model.MeetingCancelled }),
					meeting("town-hall-6f4a", "Town hall", "2026-11-03T19:00:00Z", "2026-11-03T19:30:00Z", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPNeedsAction }),
					meeting("release-week-0c11", "Release week", "2026-11-03T06:00:00Z", "2026-11-04T06:00:00Z", func(m *model.CalendarOccurrence) { m.AllDay = true }),
				},
			},
		},
		{
			name: "fragmented-cell", date: "2026-11-03", tz: ct,
			desc:     "30-minute cells. Three sessions in three repos (acme-api, acme-web, acme-docs) take turns inside the 10:00–10:30 cell; last_prompt splits the overlaps. The unmapped acme-docs session wins the cell with 13 of 30 minutes, so the proposal is low confidence with fragmented and needs_project conflicts.",
			settings: map[string]any{"grid_minutes": 30},
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				w := b.session("b", webRoot, false)
				d := b.session("c", docsRoot, false)
				b.at("15:55:00").start(a, "startup")
				b.at("16:00:00").prompt(a)
				b.at("16:03:00").tool(a, apiRoot+"/auth.go")
				b.at("16:05:00").start(w, "startup")
				b.at("16:06:00").stop(a)
				b.at("16:08:00").prompt(w)
				b.at("16:10:00").end(a, "prompt_input_exit")
				b.at("16:11:00").tool(w, webRoot+"/src/Login.tsx")
				b.at("16:12:00").start(d, "startup")
				b.at("16:14:00").stop(w)
				b.at("16:16:00").prompt(d)
				b.at("16:20:00").tool(d, docsRoot+"/guide/login.md")
				b.at("16:20:30").end(w, "prompt_input_exit")
				b.at("16:24:00").stop(d)
				b.at("16:30:00").end(d, "prompt_input_exit")
			},
			extra: extraFile{Rules: []model.Rule{apiRule("frag"), webRule("frag")}},
		},
		{
			name: "partial-cells", date: "2026-11-03", tz: ct,
			desc: "Off-grid entries and a gap mark cut cells: an entry 09:07–09:52 leaves partial cells 09:00–09:07 and 09:52–10:00 (proposal edges on the entry edges); a break 11:20–11:35 leaves 11:15–11:20, which is too small (5 < 0.34 × 15 minutes) and stays a gap; a 5-minute entry 12:05–12:10 inside one cell splits it into two proposal pieces.",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("14:45:00").start(a, "startup")
				for _, t := range [][2]string{{"14:52:00", "15:20:00"}, {"15:25:00", "15:50:00"}, {"15:55:00", "16:22:00"}, {"16:27:00", "16:55:00"}, {"17:00:00", "17:28:00"}, {"17:33:00", "18:00:00"}, {"18:05:00", "18:30:00"}} {
					b.at(t[0]).prompt(a)
					b.at(plus(t[0], 7)).tool(a, apiRoot+"/invoice.go")
					b.at(t[1]).stop(a)
				}
				b.at("18:35:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{
				Rules: []model.Rule{apiRule("partial")},
				Entries: []model.Entry{
					entry("partial/call", "2026-11-03", "2026-11-03T15:07:00Z", "2026-11-03T15:52:00Z", "prj-acme-api", "tsk-acme-api-dev", "Customer call about invoices", true),
					entry("partial/sync", "2026-11-03", "2026-11-03T18:05:00Z", "2026-11-03T18:10:00Z", "prj-internal", "", "Quick sync", false),
				},
				GapMarks: []model.GapMark{gapMark("partial/break", "2026-11-03", "2026-11-03T17:20:00Z", "2026-11-03T17:35:00Z", model.GapBreak)},
				Commits:  []model.Commit{commit(apiRoot, "2026-11-03T16:40:00Z", "ABC-123: round invoice totals", "invoice.go")},
			},
		},
		{
			name: "parallel-split-even", date: "2026-11-02", tz: ct, copySpool: "two-parallel-repos",
			desc:     "The two-parallel-repos inputs with parallel_attribution = split_even: overlapping time is shared equally (weight 0.5 each) between the acme-api and acme-web sessions.",
			settings: map[string]any{"parallel_attribution": "split_even"},
		},
		{
			name: "parallel-longest", date: "2026-11-02", tz: ct, copySpool: "two-parallel-repos",
			desc:     "The two-parallel-repos inputs with parallel_attribution = longest: the session whose whole engaged interval is longer wins every overlap.",
			settings: map[string]any{"parallel_attribution": "longest"},
		},
		{
			name: "meeting-claude-over-meeting", date: "2026-11-02", tz: ct, copySpool: "meeting-overlap",
			desc:     "The meeting-overlap inputs with meeting_precedence = claude_over_meeting: Claude attention wins the overlap with the standup and the rest of the meeting is kept; prompting during it is still multitasking.",
			settings: map[string]any{"conflicts": map[string]any{"prefer_client": false}, "meeting_precedence": "claude_over_meeting"},
		},
		{
			name: "meeting-conflict", date: "2026-11-02", tz: ct, copySpool: "meeting-overlap",
			desc:     "The meeting-overlap inputs with meeting_precedence = conflict: neither side wins the overlap; overlapping cells get no proposal and the standup is flagged multitasking.",
			settings: map[string]any{"conflicts": map[string]any{"prefer_client": false}, "meeting_precedence": "conflict"},
		},
		{
			name: "rules-config", date: "2026-11-03", tz: ct,
			desc: "Rule evaluation: a dir rule maps a session outside git (with its own description_template), a path_glob rule at a higher priority beats the repo rule for docs edits (billable overridden to false), a disabled catch-all rule is ignored, and a repo rule and a branch_regex rule at the same priority both match acme-api: a configuration error, so that time is needs_project with the tied rules as candidates.",
			events: func(b *builder) {
				n := b.session("a", notesDir, false)
				b.at("15:00:00").start(n, "startup")
				b.at("15:02:00").prompt(n)
				b.at("15:10:00").tool(n, notesDir+"/plan.md")
				b.at("15:20:00").stop(n)
				b.at("15:25:00").end(n, "prompt_input_exit")
				w := b.session("b", webRoot, false)
				b.at("15:40:00").start(w, "startup")
				b.at("15:42:00").prompt(w)
				b.at("15:50:00").tool(w, webRoot+"/docs/README.md")
				b.at("16:05:00").tool(w, webRoot+"/docs/api/orders.md")
				b.at("16:10:00").stop(w)
				b.at("16:15:00").end(w, "prompt_input_exit")
				a := b.session("c", apiRoot, false)
				b.at("16:28:00").start(a, "startup")
				b.at("16:30:00").prompt(a)
				b.at("16:40:00").tool(a, apiRoot+"/main.go")
				b.at("16:55:00").stop(a)
				b.at("17:00:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{Rules: func() []model.Rule {
				notes := rule("rules/notes", 100, model.MatchDir, notesDir, "prj-internal", "tsk-internal-notes")
				notes.Then.DescriptionTemplate = "Notes — {top_paths}"
				docs := rule("rules/docs", 150, model.MatchPathGlob, "docs/**/*.md", "prj-acme-docs", "")
				docs.Then.Billable = boolPtr(false)
				branch := rule("rules/branch", 100, model.MatchBranchRegex, "^feature/ABC-", "prj-acme-api", "")
				branch.Match.RepoID = model.RepoIDForRoot(apiRoot)
				off := rule("rules/off", 999, model.MatchDir, "/Users", "prj-internal", "")
				off.Enabled = false
				return []model.Rule{notes, docs, webRule("rules"), apiRule("rules"), branch, off}
			}()},
		},
		{
			name: "dismissed-ignored-suspended", date: "2026-11-03", tz: ct,
			desc: "A system.suspended interval (16:38–16:47Z) cuts attention inside a turn; the 09:00–09:30 proposal is dismissed (proposal.dismissed), so its time is a gap and it is listed in dismissed_proposal_ids; two pairs of overlapping entries raise overlap conflicts and the second one is ignored (conflict.ignored).",
			events: func(b *builder) {
				a := b.session("a", apiRoot, false)
				b.at("14:55:00").start(a, "startup")
				for _, t := range [][2]string{{"15:00:00", "15:20:00"}, {"15:45:00", "16:05:00"}, {"16:10:00", "16:30:00"}, {"16:35:00", "16:58:00"}} {
					b.at(t[0]).prompt(a)
					b.at(plus(t[0], 12)).tool(a, apiRoot+"/report.go")
					b.at(t[1]).stop(a)
				}
				b.at("17:00:00").end(a, "prompt_input_exit")
			},
			extra: extraFile{
				Rules:     []model.Rule{apiRule("dismiss")},
				Suspended: []model.Interval{{Start: ts3("2026-11-03T16:38:00Z"), End: ts3("2026-11-03T16:47:00Z")}},
				Entries: []model.Entry{
					entry("dismiss/planning", "2026-11-03", "2026-11-03T18:00:00Z", "2026-11-03T19:00:00Z", "prj-internal", "", "Planning", false),
					entry("dismiss/client", "2026-11-03", "2026-11-03T18:30:00Z", "2026-11-03T19:15:00Z", "prj-acme-api", "tsk-acme-api-dev", "Client call", true),
					entry("dismiss/review", "2026-11-03", "2026-11-03T20:00:00Z", "2026-11-03T20:30:00Z", "prj-acme-api", "tsk-acme-api-dev", "Code review", true),
					entry("dismiss/pairing", "2026-11-03", "2026-11-03T20:15:00Z", "2026-11-03T20:45:00Z", "prj-acme-web", "", "Pairing", true),
				},
			},
			post: func(dm model.DayModel, in *model.Inputs) {
				for _, p := range dm.Proposals {
					if !p.Start.After(ts3("2026-11-03T15:05:00Z")) && p.End.After(ts3("2026-11-03T15:05:00Z")) {
						in.DismissedProposalIDs = []string{p.ID}
					}
				}
				for _, c := range dm.Conflicts {
					if c.Kind == model.ConflictOverlap && c.Start.Equal(ts3("2026-11-03T20:15:00Z")) {
						in.IgnoredConflictIDs = []string{c.ID}
					}
				}
			},
		},
		// Codex scenarios (wp/codex-projections): Codex lines in codex/, see
		// fixturecodex_test.go.
		{
			name: "codex-alone", date: "2026-11-03", tz: ct,
			desc: "Codex only (session files, no hooks). An interactive Codex session in acme-api: a turn with a helper thread (its turn counts as a subagent, its commands as heartbeats and tools) and a command in a subdirectory (second segment); a turn whose own cwd line moves it to acme-web and that the user interrupts (turn_aborted: ends like a Stop); a turn after an idle gap that inherits acme-web and has no end (closed by the last heartbeat + 1 min). Then a codex exec session in /Users/me/notes (unattended).",
			events: func(b *builder) {
				a := b.codexSession("a", apiRoot, "codex-tui")
				b.at("15:00:00").codexStart(a)
				b.at("15:01:00").codexTurn(a)
				b.at("15:01:00.400").codexPrompt(a)
				b.at("15:03:10").codexThink(a)
				b.at("15:05:20").codexCmd(a, apiRoot)
				h := b.codexHelper(a, "a-helper")
				b.at("15:06:00").codexStart(h)
				b.at("15:06:01").codexTurn(h)
				b.at("15:09:30").codexCmd(h, apiRoot)
				b.at("15:14:00").codexCmd(h, apiRoot+"/internal")
				b.at("15:15:00").codexDone(h)
				b.at("15:17:40").codexCmd(a, apiRoot+"/internal")
				b.at("15:22:00").codexDone(a)
				b.at("15:26:00").codexTurn(a)
				b.at("15:26:00.200").codexCd(a, webRoot)
				b.at("15:26:00.500").codexPrompt(a)
				b.at("15:31:00").codexCmd(a, webRoot)
				b.at("15:38:00").codexThink(a)
				b.at("15:40:30").codexAbort(a)
				b.at("16:30:00").codexTurn(a)
				b.at("16:30:01").codexPrompt(a)
				b.at("16:41:00").codexCmd(a, webRoot)
				e := b.codexSession("e", notesDir, "codex_exec")
				b.at("18:00:00").codexStart(e)
				b.at("18:00:01").codexTurn(e)
				b.at("18:00:02").codexPrompt(e)
				b.at("18:03:00").codexCmd(e, notesDir)
				b.at("18:04:30").codexDone(e)
			},
			extra: extraFile{Rules: []model.Rule{apiRule("codex-alone"), webRule("codex-alone")},
				Commits: []model.Commit{commit(apiRoot, "2026-11-03T15:21:00Z", "ABC-123: retry the export job", "internal/export.go")}},
		},
		{
			name: "claude-codex-overlap", date: "2026-11-03", tz: ct,
			desc: "A Claude Code session in acme-api and a Codex session in acme-web at the same time: the cross-session attention sweep splits the overlap between the two agents like two Claude sessions (parallel_attribution = last_prompt). Each block carries its agent.",
			events: func(b *builder) {
				c := b.session("c", apiRoot, false)
				b.at("15:00:00").start(c, "startup")
				b.at("15:02:00").prompt(c)
				b.at("15:10:00").tool(c, apiRoot+"/handler.go")
				b.at("15:25:00").tool(c, "")
				b.at("15:31:00").stop(c)
				b.at("15:40:00").prompt(c)
				b.at("15:52:00").tool(c, apiRoot+"/handler_test.go")
				b.at("16:05:00").stop(c)
				b.at("16:20:00").end(c, "prompt_input_exit")
				x := b.codexSession("x", webRoot, "codex-tui")
				b.at("15:12:00").codexStart(x)
				b.at("15:15:00").codexTurn(x)
				b.at("15:15:00.300").codexPrompt(x)
				b.at("15:22:00").codexCmd(x, webRoot)
				b.at("15:34:00").codexCmd(x, webRoot)
				b.at("15:36:00").codexDone(x)
				b.at("15:45:00").codexTurn(x)
				b.at("15:45:00.250").codexPrompt(x)
				b.at("15:58:00").codexCmd(x, webRoot)
				b.at("16:02:00").codexDone(x)
			},
			extra: extraFile{Rules: []model.Rule{apiRule("overlap"), webRule("overlap")},
				Commits: []model.Commit{
					commit(apiRoot, "2026-11-03T16:04:00Z", "ABC-123: validate the handler input", "handler.go", "handler_test.go"),
					commit(webRoot, "2026-11-03T16:01:00Z", "Show the export status", "src/export.tsx"),
				}},
		},
		{
			settings: map[string]any{"conflicts": map[string]any{"prefer_client": false}},
			name:     "codex-meeting", date: "2026-11-03", tz: ct,
			desc: "Codex work in acme-api around an accepted 09:30–09:45 standup, with a Codex prompt at 09:36 during it: the meeting wins the overlap (meeting_over_claude) and the multitasking conflict reads \"Prompted Codex during a meeting\". A calendar_title_regex rule maps the standup.",
			events: func(b *builder) {
				a := b.codexSession("a", apiRoot, "codex-tui")
				b.at("15:00:00").codexStart(a)
				b.at("15:02:00").codexTurn(a)
				b.at("15:02:00.300").codexPrompt(a)
				b.at("15:12:00").codexCmd(a, apiRoot)
				b.at("15:24:00").codexDone(a)
				b.at("15:36:00").codexTurn(a)
				b.at("15:36:00.300").codexPrompt(a)
				b.at("15:41:00").codexCmd(a, apiRoot)
				b.at("15:48:00").codexDone(a)
				b.at("16:00:00").codexTurn(a)
				b.at("16:00:00.300").codexPrompt(a)
				b.at("16:12:00").codexCmd(a, apiRoot)
				b.at("16:25:00").codexDone(a)
			},
			extra: extraFile{
				Rules: []model.Rule{apiRule("codex-meeting"),
					rule("codex-meeting/standup", 200, model.MatchCalendarTitleRegex, "(?i)standup", "prj-internal", "tsk-internal-standup")},
				Meetings: []model.CalendarOccurrence{meeting("standup-9f3c", "Standup", "2026-11-03T15:30:00Z", "2026-11-03T15:45:00Z", nil)},
			},
		},
	}
}

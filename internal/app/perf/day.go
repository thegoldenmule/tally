package perf

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/spool"
)

// Workload knobs, calibrated so the default year has about 600k events.
const (
	minTools      = 4  // tool calls per turn: uniform in [minTools, maxTools]
	maxTools      = 40 //
	minToolGap    = 4  // seconds between tool calls: uniform in [minToolGap, maxToolGap]
	maxToolGap    = 21
	calendarAhead = 7 // days between a calendar sync and the occurrences it upserts
)

// repo is one generated repository.
type repo struct {
	id, root, name, remote string
	project                string // project id the repo rule maps to
	subdirs, files         []string
	ticket                 string // ticket prefix, e.g. ABC
	discovered             bool
	branch                 string
	branchUntil            int // day index the branch changes after
}

func defaultRepos() []*repo {
	mk := func(name, project, ticket string, subdirs []string) *repo {
		root := "/Users/me/src/" + name
		r := &repo{id: model.RepoIDForRoot(root), root: root, name: name, remote: "git@github.com:acme/" + name + ".git",
			project: project, ticket: ticket, subdirs: subdirs}
		for _, sd := range subdirs {
			for _, f := range []string{"main.go", "handler.go", "store.go", "util.go", "types.ts", "index.tsx", "README.md", "config.yaml"} {
				r.files = append(r.files, root+"/"+sd+"/"+f)
			}
		}
		return r
	}
	return []*repo{
		mk("acme-api", "p-acme-api", "ABC", []string{"cmd", "internal/server", "internal/store", "internal/auth", "docs"}),
		mk("acme-web", "p-acme-web", "ABC", []string{"src/app", "src/components", "src/api", "tests"}),
		mk("globex-etl", "p-globex", "GLX", []string{"pipelines", "jobs", "schemas", "docs"}),
		mk("infra", "p-internal", "OPS", []string{"terraform", "k8s", "scripts"}),
		mk("dotfiles", "", "", []string{"nvim", "zsh"}), // personal; no rule
	}
}

// yearState is carried from one day to the next.
type yearState struct {
	sleepStart time.Time // laptop closed at; zero before the first workday
	approvals  []pendingApproval
	ticket     int
}

type pendingApproval struct {
	date    model.LocalDate
	entries []model.Entry
	reopen  bool
}

// dayKind is what a day looks like.
type dayKind int

const (
	dayOff dayKind = iota
	dayWork
	dayCrunch
	dayWeekendLight
)

var holidays = map[[2]int]bool{
	{1, 1}: true, {1, 19}: true, {5, 25}: true, {7, 3}: true, {9, 7}: true,
	{11, 26}: true, {11, 27}: true, {12, 24}: true, {12, 25}: true, {12, 28}: true,
	{12, 29}: true, {12, 30}: true, {12, 31}: true,
}

func (g *Generator) dayRNG(idx int, salt uint64) *rand.Rand {
	return rand.New(rand.NewPCG(g.opts.Seed, uint64(idx)<<8|salt))
}

// crunchIndex is the day index of the crunch day: the first Wednesday at
// or after 78% of the range.
func (g *Generator) crunchIndex() int {
	for i := g.opts.Days * 78 / 100; i < g.opts.Days; i++ {
		if g.opts.From.AddDays(i).Weekday() == time.Wednesday {
			return i
		}
	}
	return -1
}

func (g *Generator) kindOf(idx int, d model.LocalDate) dayKind {
	if idx == g.crunchIndex() {
		return dayCrunch
	}
	if holidays[[2]int{int(d.Month), d.Day}] || (d.Month == time.August && d.Day >= 10 && d.Day <= 21) {
		return dayOff
	}
	if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
		if g.dayRNG(idx, 9).Float64() < 0.1 {
			return dayWeekendLight
		}
		return dayOff
	}
	return dayWork
}

// wall returns the instant at minute m (fractional) of local day d.
func (g *Generator) wall(d model.LocalDate, m float64) time.Time {
	whole := int(m)
	return intervals.WallTime(d, g.loc, whole).Add(time.Duration((m - float64(whole)) * float64(time.Minute)))
}

// between returns a uniform duration in [lo, hi) seconds.
func between(r *rand.Rand, lo, hi int) time.Duration {
	if hi <= lo {
		return time.Duration(lo) * time.Second
	}
	return time.Duration(lo+r.IntN(hi-lo)) * time.Second
}

func (g *Generator) bootstrap() ([]item, error) {
	at := g.opts.From.Start(g.loc).Add(5 * time.Minute)
	var out []item
	add := func(stream string, data any, src events.Source) error {
		it, err := draft(stream, data, at, src, events.ActorUser)
		if err == nil {
			out = append(out, it)
			at = at.Add(time.Second)
		}
		return err
	}
	set := func(key string, v any) error {
		b, _ := json.Marshal(v)
		return add(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: b}, events.SourceUser)
	}
	if err := set("timezone", g.opts.Zone); err != nil {
		return nil, err
	}
	if err := set("identity.emails", []string{"me@example.com"}); err != nil {
		return nil, err
	}
	clients := []struct{ id, code, name string }{{"c-acme", "ACME", "Acme Corp"}, {"c-globex", "GLX", "Globex"}, {"c-internal", "INT", "Internal"}}
	for _, c := range clients {
		if err := add(events.CatalogStream(c.id), events.ClientCreatedV1{Code: c.code, Name: c.name, BillableDefault: c.id != "c-internal"}, events.SourceUser); err != nil {
			return nil, err
		}
	}
	projects := []struct{ id, client, code, name string }{
		{"p-acme-api", "c-acme", "ACME-API", "Acme API"}, {"p-acme-web", "c-acme", "ACME-WEB", "Acme web app"},
		{"p-acme-support", "c-acme", "ACME-SUP", "Acme support"}, {"p-globex", "c-globex", "GLX-ETL", "Globex ETL"},
		{"p-globex-meet", "c-globex", "GLX-MTG", "Globex meetings"}, {"p-internal", "c-internal", "INT-OPS", "Internal ops"},
		{"p-meetings", "c-internal", "INT-MTG", "Internal meetings"}, {"p-docs", "c-internal", "INT-DOC", "Documentation"},
	}
	for _, p := range projects {
		if err := add(events.CatalogStream(p.id), events.ProjectCreatedV1{ClientID: p.client, Code: p.code, Name: p.name,
			BillableDefault: p.client != "c-internal"}, events.SourceUser); err != nil {
			return nil, err
		}
		for i, t := range []string{"dev", "review"} {
			if err := add(events.CatalogStream(fmt.Sprintf("t-%s-%d", p.id[2:], i)), events.TaskCreatedV1{ProjectID: p.id,
				Code: p.code + "-" + t, Name: t, BillableDefault: p.client != "c-internal"}, events.SourceUser); err != nil {
				return nil, err
			}
		}
	}
	for _, r := range g.ruleSet() {
		if err := add(events.RuleStream(r.ID), events.RuleCreatedV1{Rule: r}, events.SourceUser); err != nil {
			return nil, err
		}
	}
	if err := add(events.CalendarStream(calendarSource), events.CalendarSourceAddedV1{Kind: model.CalendarICSURL,
		DisplayName: "Work", SecretRef: "calendar:" + calendarSource, Host: "calendar.example.com"}, events.SourceUser); err != nil {
		return nil, err
	}
	return out, nil
}

const calendarSource = "cal-work"

func (g *Generator) ruleSet() []model.Rule {
	yes := true
	var out []model.Rule
	prio := 100
	for _, r := range g.repos {
		if r.project == "" {
			continue
		}
		out = append(out, model.Rule{ID: "r-repo-" + r.name, Priority: prio, Enabled: true,
			Match: model.RuleMatch{Kind: model.MatchRepo, Value: r.id}, Then: model.RuleThen{ProjectID: r.project}})
		prio += 10
	}
	out = append(out,
		model.Rule{ID: "r-hotfix", Priority: 300, Enabled: true, Match: model.RuleMatch{Kind: model.MatchBranchRegex, Value: `^hotfix/`},
			Then: model.RuleThen{ProjectID: "p-acme-support", Billable: &yes}},
		model.Rule{ID: "r-docs", Priority: 250, Enabled: true, Match: model.RuleMatch{Kind: model.MatchPathGlob, Value: "**/docs/**"},
			Then: model.RuleThen{ProjectID: "p-docs"}},
		model.Rule{ID: "r-standup", Priority: 200, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: `(?i)standup|team sync|1:1`},
			Then: model.RuleThen{ProjectID: "p-meetings"}},
		model.Rule{ID: "r-globex-meet", Priority: 210, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: `(?i)globex`},
			Then: model.RuleThen{ProjectID: "p-globex-meet"}},
		model.Rule{ID: "r-acme-org", Priority: 190, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarOrganizer, Value: "pm@acme.example"},
			Then: model.RuleThen{ProjectID: "p-acme-api"}},
		model.Rule{ID: "r-dir-scratch", Priority: 50, Enabled: true, Match: model.RuleMatch{Kind: model.MatchDir, Value: "/Users/me/scratch"},
			Then: model.RuleThen{ProjectID: "p-internal"}},
	)
	return out
}

// day returns every item of local day d (index idx).
func (g *Generator) day(idx int, d model.LocalDate) ([]item, error) {
	var out []item
	r := g.dayRNG(idx, 1)
	cal, err := g.calendarSync(idx, d)
	if err != nil {
		return nil, err
	}
	out = append(out, cal...)
	changes, err := g.yearChanges(idx, d)
	if err != nil {
		return nil, err
	}
	out = append(out, changes...)

	kind := g.kindOf(idx, d)
	if kind == dayOff {
		return out, nil
	}
	sim := g.simulate(idx, d, kind, r)
	start, end, lunchStart, lunchEnd := sim.start, sim.end, sim.lunchStart, sim.lunchEnd
	if sim.err != nil {
		return nil, sim.err
	}

	// The night's suspend ends just before the day starts.
	if !g.state.sleepStart.IsZero() {
		it, err := draft(events.SystemStream, events.SystemSuspendedV1{Start: g.state.sleepStart.UTC(), End: start.Add(-between(r, 120, 900)).UTC()},
			start.Add(-time.Minute), events.SourceSystem, events.ActorDaemon)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	appr, err := g.approvals(start.Add(-5 * time.Minute))
	if err != nil {
		return nil, err
	}
	out = append(out, appr...)
	out = append(out, sim.items...)
	g.rep.Sessions += sim.sessions
	g.rep.Turns += sim.turns

	commits, err := sim.commits()
	if err != nil {
		return nil, err
	}
	out = append(out, commits...)

	if kind != dayWeekendLight {
		if r.Float64() < 0.3 { // a lunch nap of the laptop
			it, err := draft(events.SystemStream, events.SystemSuspendedV1{Start: lunchStart.Add(2 * time.Minute).UTC(), End: lunchEnd.Add(-3 * time.Minute).UTC()},
				lunchEnd.Add(-2*time.Minute), events.SourceSystem, events.ActorDaemon)
			if err != nil {
				return nil, err
			}
			out = append(out, it)
		}
		if idx < g.opts.Days-min(3, g.opts.Days/7) && r.Float64() < 0.88 { // the last days stay unreviewed
			edits, err := g.review(r, d, start, end, lunchStart, lunchEnd, sim)
			if err != nil {
				return nil, err
			}
			out = append(out, edits...)
		}
	}
	g.state.sleepStart = sim.last.Add(between(r, 20*60, 120*60))
	if sim.last.Before(end) {
		g.state.sleepStart = end.Add(between(r, 20*60, 120*60))
	}
	return out, nil
}

// simulate runs the Claude sessions of day d of the given kind.
func (g *Generator) simulate(idx int, d model.LocalDate, kind dayKind, r *rand.Rand) *daySim {
	sim := &daySim{g: g, r: r, d: d, idx: idx, meetings: g.finalMeetings(idx, d)}
	lanes := 1
	switch kind {
	case dayCrunch:
		sim.start, sim.end = g.wall(d, 7*60), g.wall(d, 21*60+30)
		sim.lunchStart = g.wall(d, 12*60+30)
		sim.lunchEnd = sim.lunchStart.Add(20 * time.Minute)
		lanes = 4
	case dayWeekendLight:
		sim.start = g.wall(d, 10*60+float64(r.IntN(60)))
		sim.end = sim.start.Add(between(r, 60*60, 150*60))
		sim.lunchStart, sim.lunchEnd = sim.end, sim.end
	default:
		sim.start = g.wall(d, 8*60+15+float64(r.IntN(45)))
		sim.end = g.wall(d, 17*60+float64(r.IntN(75)))
		sim.lunchStart = g.wall(d, 12*60+float64(r.IntN(30)))
		sim.lunchEnd = sim.lunchStart.Add(between(r, 40*60, 60*60))
		switch x := r.Float64(); {
		case x < 0.2:
			lanes = 1
		case x < 0.8:
			lanes = 2
		default:
			lanes = 3
		}
	}
	if kind == dayWeekendLight {
		sim.lane(0, sim.start, []*repo{g.repos[4], g.repos[3]})
		return sim
	}
	primary := g.repos[r.IntN(4)]
	for l := 0; l < lanes; l++ {
		pool := []*repo{primary, g.repos[r.IntN(4)], g.repos[r.IntN(4)]}
		if l > 0 {
			pool = []*repo{g.repos[r.IntN(4)], g.repos[r.IntN(4)], primary}
		}
		sim.lane(l, sim.start.Add(time.Duration(l)*between(r, 8*60, 35*60)), pool)
	}
	return sim
}

// SpoolRecords returns n hook records of the workdays after the generated
// range (as `tally hook` would have spooled them), for an ingest run.
func (g *Generator) SpoolRecords(n int) []*spool.Record {
	var out []*spool.Record
	for k := 0; len(out) < n; k++ {
		idx := g.opts.Days + k
		d := g.opts.From.AddDays(idx)
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		sim := g.simulate(idx, d, dayWork, g.dayRNG(idx, 1))
		sort.SliceStable(sim.items, func(a, b int) bool { return sim.items[a].at.Before(sim.items[b].at) })
		for _, it := range sim.items {
			if it.rec != nil && len(out) < n {
				out = append(out, it.rec)
			}
		}
	}
	return out
}

// yearChanges are the occasional settings, catalog and rule edits.
func (g *Generator) yearChanges(idx int, d model.LocalDate) ([]item, error) {
	at := g.wall(d, 7*60+50)
	set := func(key string, v any) (item, error) {
		b, _ := json.Marshal(v)
		return draft(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: b}, at, events.SourceUser, events.ActorUser)
	}
	var out []item
	add := func(it item, err error) error {
		if err == nil {
			out = append(out, it)
			at = at.Add(time.Second)
		}
		return err
	}
	var err error
	switch idx {
	case 40:
		err = add(set("min_cell_fill", 0.4))
	case 75:
		err = add(set("idle_threshold", "15m"))
	case 110:
		err = add(set("min_cell_fill", 0.34))
	case 130:
		if err = add(draft(events.CatalogStream("p-globex-2"), events.ProjectCreatedV1{ClientID: "c-globex", Code: "GLX-RPT",
			Name: "Globex reporting", BillableDefault: true}, at, events.SourceUser, events.ActorUser)); err == nil {
			err = add(draft(events.RuleStream("r-globex-reports"), events.RuleCreatedV1{Rule: model.Rule{ID: "r-globex-reports", Priority: 260, Enabled: true,
				Match: model.RuleMatch{Kind: model.MatchPathGlob, Value: "**/reports/**", RepoID: g.repos[2].id},
				Then:  model.RuleThen{ProjectID: "p-globex-2"}}}, at, events.SourceUser, events.ActorUser))
		}
	case 160:
		err = add(set("idle_threshold", "10m"))
	case 200:
		err = add(draft(events.RuleStream("r-hotfix"), events.RuleUpdatedV1{Rule: model.Rule{ID: "r-hotfix", Priority: 310, Enabled: true,
			Match: model.RuleMatch{Kind: model.MatchBranchRegex, Value: `^(hotfix|fix)/`}, Then: model.RuleThen{ProjectID: "p-acme-support"}}},
			at, events.SourceUser, events.ActorUser))
	case 250:
		name := "Acme web (v2)"
		err = add(draft(events.CatalogStream("p-acme-web"), events.ProjectUpdatedV1{Name: &name}, at, events.SourceUser, events.ActorUser))
	case 300:
		err = add(set("grid_minutes", 15))
	}
	return out, err
}

// approvals approves the days reviewed earlier, at at.
func (g *Generator) approvals(at time.Time) ([]item, error) {
	var out []item
	for _, p := range g.state.approvals {
		ids := make([]string, 0, len(p.entries))
		for _, e := range p.entries {
			ids = append(ids, e.ID)
		}
		it, err := draft(events.DayStream(p.date), events.DayApprovedV1{EntriesHash: daymodel.EntriesHash(p.date, p.entries), EntryIDs: ids},
			at, events.SourceUser, events.ActorUser)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
		at = at.Add(2 * time.Second)
		if !p.reopen {
			continue
		}
		// Reopen, fix one entry, approve again.
		it, err = draft(events.DayStream(p.date), events.DayReopenedV1{EntriesHash: daymodel.EntriesHash(p.date, p.entries)}, at.Add(time.Minute), events.SourceUser, events.ActorUser)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
		e := &p.entries[0]
		desc := e.Description + " (fixed)"
		it, err = draft(events.EntryStream(e.ID), events.EntryUpdatedV1{Description: &desc}, at.Add(2*time.Minute), events.SourceUser, events.ActorUser)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
		e.Version++
		it, err = draft(events.DayStream(p.date), events.DayApprovedV1{EntriesHash: daymodel.EntriesHash(p.date, p.entries), EntryIDs: ids},
			at.Add(3*time.Minute), events.SourceUser, events.ActorUser)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	g.state.approvals = nil
	return out, nil
}

// review is the end-of-day review: entries accepted from the suggestions
// (morning and afternoon blocks on the grid), a few adjustments, a lunch
// gap mark, the odd dismissal; the day is approved the next work morning.
func (g *Generator) review(r *rand.Rand, d model.LocalDate, start, end, lunchStart, lunchEnd time.Time, sim *daySim) ([]item, error) {
	at := maxTime(end, sim.last).Add(between(r, 5*60, 30*60))
	var out []item
	add := func(stream string, data any) error {
		it, err := draft(stream, data, at, events.SourceUser, events.ActorUser)
		if err == nil {
			out = append(out, it)
			at = at.Add(between(r, 3, 40))
		}
		return err
	}
	grid := func(t time.Time, up bool) time.Time {
		tt := t.Truncate(15 * time.Minute)
		if up && tt.Before(t) {
			tt = tt.Add(15 * time.Minute)
		}
		return tt
	}
	var blocks [][2]time.Time
	for _, span := range [][2]time.Time{{grid(start, true), grid(lunchStart, false)}, {grid(lunchEnd, true), grid(end, false)}} {
		cur := span[0]
		for cur.Before(span[1]) {
			next := cur.Add(time.Duration(4+r.IntN(9)) * 15 * time.Minute)
			if next.After(span[1]) {
				next = span[1]
			}
			blocks = append(blocks, [2]time.Time{cur, next})
			cur = next
		}
	}
	var entries []model.Entry
	for _, b := range blocks {
		rp := sim.repoAt(b[0])
		project := rp.project
		if project == "" {
			project = "p-internal"
		}
		id := mintULID(at, r)
		origin := model.OriginProposal
		var snap *model.ProposalSnapshot
		if r.Float64() < 0.25 {
			origin = model.OriginUser
		} else {
			sum := sha256.Sum256([]byte(id))
			snap = &model.ProposalSnapshot{EngineVersion: 1, ProposalID: hex.EncodeToString(sum[:8]), Confidence: model.ConfidenceHigh,
				Evidence: []model.Evidence{}}
		}
		desc := rp.name + " · " + rp.branch
		if err := add(events.EntryStream(id), events.EntryCreatedV1{Date: d, Start: b[0].UTC(), End: b[1].UTC(), ProjectID: project,
			Description: desc, Billable: project != "p-internal", Origin: origin, ProposalSnapshot: snap}); err != nil {
			return nil, err
		}
		entries = append(entries, model.Entry{ID: id, Date: d, Version: 1, Start: b[0], End: b[1]})
	}
	if len(entries) == 0 {
		return out, nil
	}
	if r.Float64() < 0.25 { // resize one entry
		e := &entries[r.IntN(len(entries))]
		ne := e.End.Add(-15 * time.Minute)
		if ne.After(e.Start) {
			if err := add(events.EntryStream(e.ID), events.EntryUpdatedV1{End: ptr(ne.UTC())}); err != nil {
				return nil, err
			}
			e.End = ne
			e.Version++
		}
	}
	if r.Float64() < 0.05 && len(entries) > 1 { // delete one entry
		k := r.IntN(len(entries))
		if err := add(events.EntryStream(entries[k].ID), events.EntryDeletedV1{Reason: "user"}); err != nil {
			return nil, err
		}
		entries = append(entries[:k], entries[k+1:]...)
	}
	if r.Float64() < 0.6 {
		if err := add(events.DayStream(d), events.GapMarkedV1{GapID: mintULID(at, r), Start: lunchStart.UTC(), End: lunchEnd.UTC(), Kind: model.GapBreak}); err != nil {
			return nil, err
		}
	}
	if r.Float64() < 0.1 {
		sum := sha256.Sum256([]byte(d.String()))
		if err := add(events.DayStream(d), events.ProposalDismissedV1{ProposalIDs: []string{hex.EncodeToString(sum[:8])}}); err != nil {
			return nil, err
		}
	}
	if r.Float64() < 0.05 {
		sum := sha256.Sum256([]byte("conflict" + d.String()))
		if err := add(events.DayStream(d), events.ConflictIgnoredV1{ConflictID: hex.EncodeToString(sum[:8])}); err != nil {
			return nil, err
		}
	}
	g.state.approvals = append(g.state.approvals, pendingApproval{date: d, entries: entries, reopen: r.Float64() < 0.03})
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

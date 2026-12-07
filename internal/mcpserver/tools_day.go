package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// Tier U tools 8–19 (docs/MCP-PLAN.md §5.3): accept_suggestions,
// dismiss_suggestions, create_entry, update_entry, split_entry,
// merge_entries, delete_entries, fill_gap, unmark_gap, resolve_conflict,
// undo and export. Each is one existing day command (plus reads of the day
// for versions and hashes), so validation, the 423 day lock, 409
// optimistic concurrency, undo and the actor header all apply unchanged.
//
// Every write tool returns a [writeOut]: the correlation_id undo takes, the
// changed entries in compact form, the deleted entry ids and the changed
// days with their status. The days' inputs_hash and entries_hash never
// reach the model; the tools read them where a command needs them.

func init() { registrars = append(registrars, (*Server).registerDayTools) }

func (s *Server) registerDayTools(srv *mcp.Server) {
	addTool(s, srv, toolSpec{name: "accept_suggestions", title: "Accept suggestions", tier: tierU,
		description: "Turn suggestions (from get_day) into timesheet entries, by id or all of the day's current suggestions. " +
			"If the day's inputs change between reading and accepting (live activity today), the tool re-reads the day once and retries " +
			"when every requested suggestion is still there; otherwise it lists the current suggestions."},
		s.acceptSuggestions)
	addTool(s, srv, toolSpec{name: "dismiss_suggestions", title: "Dismiss suggestions", tier: tierU, idempotent: true,
		description: "Hide suggestions of a day, or show dismissed ones again with restore (get_day lists dismissed_suggestion_ids)."},
		s.dismissSuggestions)
	addTool(s, srv, toolSpec{name: "create_entry", title: "Create an entry", tier: tierU,
		description: "Add a timesheet entry. An entry crossing local midnight comes back as two entries, one per day; to cross midnight, give end in RFC 3339 (the next day). " +
			"billable defaults to the project's billable default."},
		s.createEntry)
	addTool(s, srv, toolSpec{name: "update_entry", title: "Update an entry", tier: tierU,
		description: "Edit an entry: move or resize it (start, end), assign or change its project and task (\"\" clears), " +
			"or change its description or billable flag. Changing the project clears the task unless task is given, " +
			"and applies the new project's billable default unless billable is given. " +
			"expected_version defaults to the entry's current version (last writer wins)."},
		s.updateEntry)
	addTool(s, srv, toolSpec{name: "split_entry", title: "Split an entry", tier: tierU,
		description: "Cut an entry in two at a time strictly inside it; both halves keep its project, task and description."},
		s.splitEntry)
	addTool(s, srv, toolSpec{name: "merge_entries", title: "Merge entries", tier: tierU, destructive: true,
		description: "Merge two or more entries of one day into the earliest-starting one, which then spans from the earliest start to the latest end; " +
			"the others are deleted (undo restores them)."},
		s.mergeEntries)
	addTool(s, srv, toolSpec{name: "delete_entries", title: "Delete entries", tier: tierU, destructive: true,
		description: "Delete entries of one day in one step (undo restores them)."},
		s.deleteEntries)
	addTool(s, srv, toolSpec{name: "fill_gap", title: "Fill a gap", tier: tierU,
		description: "Account for a stretch of a gap: as project books it as an entry (project required); " +
			"as break, personal, non_billable or unknown marks it (unknown acknowledges unaccounted time). " +
			"A mark's gap_id is what unmark_gap takes."},
		s.fillGap)
	addTool(s, srv, toolSpec{name: "unmark_gap", title: "Unmark a gap", tier: tierU, idempotent: true,
		description: "Remove a gap mark (get_day lists gap_marks with their gap_id)."},
		s.unmarkGap)
	addTool(s, srv, toolSpec{name: "resolve_conflict", title: "Resolve a conflict", tier: tierU,
		description: "Settle a conflict from get_day. give: its time goes to one party, entry_id for an overlap conflict, " +
			"otherwise candidate_id from get_day (or the legacy candidate filters project_id, task_id, billable and rule_id). " +
			"split_even: the time is divided evenly among the parties. Pass the candidate_ids you reviewed in get_day " +
			"to ensure the split uses that same set of candidates. ignore hides the conflict; unignore shows it again " +
			"(get_day lists ignored_conflict_ids)."},
		s.resolveConflict)
	addTool(s, srv, toolSpec{name: "undo", title: "Undo", tier: tierU,
		description: "Undo the write with this correlation_id (every write tool returns one), or redo an undone one with redo. " +
			"Refused when it is already undone or a later change superseded it."},
		s.undo)
	addTool(s, srv, toolSpec{name: "export", title: "Export approved days", tier: tierU, idempotent: true,
		description: "Write approved entries from..to (inclusive) to a local csv or json file under tally's exports folder and return its path. " +
			"Only approved days are exported; days already exported unchanged reuse the earlier file."},
		s.export)
}

// --- shared write plumbing -------------------------------------------------

// commandDoc is the API's CommandResult (internal/api/apitypes), the
// response of every day command. The days' inputs_hash and entries_hash
// are not decoded: no tool output carries them (§5.1).
type commandDoc struct {
	CorrelationID   string            `json:"correlation_id"`
	Entries         []model.Entry     `json:"entries"`
	DeletedEntryIDs []string          `json:"deleted_entry_ids"`
	GapMarks        []model.GapMark   `json:"gap_marks"`
	Dates           []model.LocalDate `json:"dates"`
	Days            []struct {
		Date model.LocalDate `json:"date"`
	} `json:"days"`
}

// writeDayOut is a day a write changed, read back after it.
type writeDayOut struct {
	Date       string `json:"date"`
	Status     string `json:"status,omitempty"`
	Unresolved *int   `json:"unresolved,omitempty"`
}

// writeOut is the result of every write tool (§5.1 "Write results").
type writeOut struct {
	CorrelationID   string        `json:"correlation_id"`
	Entries         []entryOut    `json:"entries"`
	DeletedEntryIDs []string      `json:"deleted_entry_ids"`
	GapMarks        []gapMarkOut  `json:"gap_marks,omitempty"`
	Days            []writeDayOut `json:"days"`
	Note            string        `json:"note,omitempty"`
}

// noChange is the note of a command that changed nothing (no events, so
// no correlation id).
const noChange = "nothing changed (the entry already had these values); there is nothing to undo"

// hintRefetch is added to a 409 of a write: the day changed since it was
// read (a stale version, stale suggestions, a conflict that is gone).
const hintRefetch = "call get_day again"

// writeErr maps a write's error: a 409 that names a reason (a stale
// version, stale suggestions, a conflict that is gone: the day commands put
// the reason in the problem's first error detail) gets [hintRefetch].
// Everything else is left to addTool's mapping (a 423 gets the reopen hint
// there); a 409 without details, such as "the system time zone has no IANA
// name", is not fixed by refetching.
func writeErr(err error) error {
	var se *client.StatusError
	if errors.As(err, &se) && se.Status == http.StatusConflict && len(se.Messages) > 0 {
		return &toolErr{msg: toolError(err).Error() + "\n" + hintRefetch, cause: err}
	}
	return err
}

// command sends one day command and decodes its CommandResult. Writes are
// never retried (conn.do).
func (s *Server) command(ctx context.Context, method, path string, hdr http.Header, body any) (commandDoc, error) {
	var doc commandDoc
	_, err := s.conn.do(ctx, method, path, hdr, body, &doc)
	return doc, err
}

// write is command plus [writeErr] and [Server.writeResult].
func (s *Server) write(ctx context.Context, method, path string, body any) (any, error) {
	doc, err := s.command(ctx, method, path, nil, body)
	if err != nil {
		return nil, writeErr(err)
	}
	return s.writeResult(ctx, doc, ""), nil
}

// writeResult shapes a CommandResult and reads back each changed day (its
// status, and its zone for the times) and the catalog (names, reloaded
// once when the result names a project or task created moments ago). The
// write has happened by then, so writeResult never fails: a tool error
// would hide the correlation id, and the model would repeat the write.
// When a read fails, the result falls back to no status (day), the
// settings zone or UTC (zone) or raw ids (catalog), and the note says so.
func (s *Server) writeResult(ctx context.Context, doc commandDoc, note string) writeOut {
	out := writeOut{CorrelationID: doc.CorrelationID, Entries: []entryOut{}, DeletedEntryIDs: nonNil(doc.DeletedEntryIDs),
		Days: []writeDayOut{}, Note: note}
	if doc.CorrelationID == "" && note == "" {
		out.Note = noChange
	}
	var unread []string
	dates := map[string]bool{}
	for _, d := range doc.Dates {
		dates[d.String()] = true
	}
	for _, d := range doc.Days {
		dates[d.Date.String()] = true
	}
	var failed []string
	var loc *time.Location
	for _, d := range slices.Sorted(maps.Keys(dates)) {
		ds := writeDayOut{Date: d}
		var dm model.DayModel
		if err := s.conn.get(ctx, "/api/days/"+pathEscape(d), &dm); err != nil {
			failed = append(failed, d)
		} else {
			n := daymodel.Unresolved(dm)
			ds.Status, ds.Unresolved = string(dm.Status), &n
			if loc == nil {
				loc, _ = zoneOfDay(dm)
			}
		}
		out.Days = append(out.Days, ds)
	}
	if len(failed) > 0 {
		unread = append(unread, "the status of "+strings.Join(failed, ", "))
	}
	if loc == nil {
		var err error
		if loc, err = s.zone(ctx); err != nil {
			loc = time.UTC
			unread = append(unread, "the time zone (times are in UTC)")
		}
	}
	// Names are only needed for entries (gap marks name no project).
	cat := newCatalog(model.Catalog{})
	if len(doc.Entries) > 0 {
		var ids []string
		for _, e := range doc.Entries {
			ids = append(ids, e.ProjectID, e.TaskID)
		}
		if c, err := s.catalogCovering(ctx, ids...); err == nil {
			cat = c
		} else {
			unread = append(unread, "project and task names (ids only)")
		}
	}
	sh := shaper{cat: cat, loc: loc}
	for _, e := range doc.Entries {
		out.Entries = append(out.Entries, sh.entry(e))
	}
	for _, g := range doc.GapMarks {
		out.GapMarks = append(out.GapMarks, sh.gapMark(g))
	}
	switch {
	case len(unread) == 0:
	case out.CorrelationID == "": // nothing was written (noChange says so)
		out.Note = strings.TrimSpace(out.Note + " Could not read back " + strings.Join(unread, ", ") + "; call get_day.")
	default:
		out.Note = strings.TrimSpace(out.Note + " tally applied the write (correlation_id " + out.CorrelationID +
			"), but could not read back " + strings.Join(unread, ", ") + ". Do not repeat the call: call get_day to see the result.")
	}
	return out
}

// loadDay reads the DayModel of date.
func (s *Server) loadDay(ctx context.Context, date model.LocalDate) (model.DayModel, error) {
	var dm model.DayModel
	err := s.conn.get(ctx, "/api/days/"+date.String(), &dm)
	return dm, err
}

// zoneOfDay is the zone of a DayModel.
func zoneOfDay(dm model.DayModel) (*time.Location, error) {
	return loadZone(dm.Timezone)
}

// entryOn finds entry id among the entries of dm.
func entryOn(dm model.DayModel, id string) (model.Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return model.Entry{}, errorf("entry_id is empty; get_day lists the day's entries")
	}
	for _, e := range dm.Entries {
		if e.ID == id {
			return e, nil
		}
	}
	return model.Entry{}, errorf(fmt.Sprintf("no entry %s on %s (deleted, or on another day); get_day lists the day's entries", id, dm.Date))
}

// versionsOf maps each of ids to its current version on dm: merge and
// delete fill in expected_versions themselves (§5.3).
func versionsOf(dm model.DayModel, ids []string) ([]string, map[string]int64, error) {
	clean := make([]string, 0, len(ids))
	vs := map[string]int64{}
	for _, id := range ids {
		e, err := entryOn(dm, id)
		if err != nil {
			return nil, nil, err
		}
		if _, dup := vs[e.ID]; dup {
			continue
		}
		clean = append(clean, e.ID)
		vs[e.ID] = e.Version
	}
	return clean, vs, nil
}

// expectedOr returns the expected_version input, or the entry's current
// version when it is omitted (last writer wins, like a fresh UI action).
func expectedOr(in *int64, e model.Entry) (int64, error) {
	if in == nil {
		return e.Version, nil
	}
	if *in <= 0 {
		return 0, errorf("expected_version must be a positive entry version (get_day lists each entry's version); leave it out to use the current one")
	}
	return *in, nil
}

// --- accept_suggestions ----------------------------------------------------

type acceptIn struct {
	Date          string   `json:"date,omitempty" jsonschema:"Local day, YYYY-MM-DD (default: today)"`
	SuggestionIDs []string `json:"suggestion_ids,omitempty" jsonschema:"Ids of the suggestions to accept (from get_day)"`
	All           bool     `json:"all,omitempty" jsonschema:"Accept every current suggestion of the day instead of suggestion_ids"`
}

// acceptBody is the acceptProposals request.
type acceptBody struct {
	ProposalIDs []string `json:"proposal_ids,omitempty"`
	All         bool     `json:"all,omitempty"`
	InputsHash  string   `json:"inputs_hash"`
}

func (s *Server) acceptSuggestions(ctx context.Context, in acceptIn) (any, error) {
	date, err := s.dateOrToday(ctx, "date", in.Date)
	if err != nil {
		return nil, err
	}
	ids := cleanList(in.SuggestionIDs)
	switch {
	case in.All && len(ids) > 0:
		return nil, errorf("give suggestion_ids or all, not both")
	case !in.All && len(ids) == 0:
		return nil, errorf("give suggestion_ids (from get_day) or all: true")
	}
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	if in.All {
		if len(dm.Proposals) == 0 {
			return nil, errorf(fmt.Sprintf("%s has no suggestions to accept", date))
		}
		for _, p := range dm.Proposals {
			ids = append(ids, p.ID)
		}
	} else if missing := missingProposals(dm, ids); len(missing) > 0 {
		return nil, s.suggestionsChanged(ctx, dm, missing, "not current suggestions of "+date.String(), "accept")
	}
	body := acceptBody{ProposalIDs: ids, All: in.All, InputsHash: dm.InputsHash}
	if in.All {
		body.ProposalIDs = nil
	}
	path := "/api/days/" + date.String() + "/accept"
	note := ""
	for attempt := 0; ; attempt++ {
		s.hook("accept_suggestions.before_write") // the accept race (§10)
		doc, err := s.command(ctx, http.MethodPost, path, nil, body)
		if err == nil {
			return s.writeResult(ctx, doc, note), nil
		}
		if attempt > 0 || !isInputsHashConflict(err) {
			return nil, writeErr(err)
		}
		// The day's inputs changed between the read and the accept (on
		// today, usually this session's own hook heartbeats, §9). Re-read
		// once: retry when every suggestion asked for is still there
		// unchanged (its id is a hash of its date, span and key; its
		// description and confidence are compared too, because new evidence
		// can change them under the same id), so the result is what the
		// caller chose; otherwise say what changed.
		cur, err := s.loadDay(ctx, date)
		if err != nil {
			return nil, err
		}
		if missing := changedProposals(dm, cur, ids); len(missing) > 0 {
			return nil, s.suggestionsChanged(ctx, cur, missing, "gone or changed since the day was read (its activity changed)", "accept")
		}
		// Retry with the ids that were read, so "all" accepts exactly the
		// suggestions it saw, not ones that appeared since.
		body = acceptBody{ProposalIDs: ids, InputsHash: cur.InputsHash}
		note = "the day's inputs changed while accepting; the suggestions were re-read and were unchanged, so the accept was retried once"
	}
}

// isInputsHashConflict reports a 409 whose reason is a stale inputs_hash
// (the reason is the problem's first error detail, internal/api/days).
func isInputsHashConflict(err error) bool {
	if statusOf(err) != http.StatusConflict {
		return false
	}
	var se *client.StatusError
	return errors.As(err, &se) && slices.Contains(se.Messages, "inputs_hash")
}

// missingProposals returns the ids that are not suggestions of dm.
func missingProposals(dm model.DayModel, ids []string) []string {
	var missing []string
	for _, id := range ids {
		if !slices.ContainsFunc(dm.Proposals, func(p model.Proposal) bool { return p.ID == id }) {
			missing = append(missing, id)
		}
	}
	return missing
}

// changedProposals returns the ids that are not suggestions of cur, or
// whose description or confidence differs from the same id's in was.
func changedProposals(was, cur model.DayModel, ids []string) []string {
	before := map[string]model.Proposal{}
	for _, p := range was.Proposals {
		before[p.ID] = p
	}
	now := map[string]model.Proposal{}
	for _, p := range cur.Proposals {
		now[p.ID] = p
	}
	var changed []string
	for _, id := range ids {
		b := before[id]
		n, ok := now[id]
		if !ok || b.Description != n.Description || b.Confidence != n.Confidence {
			changed = append(changed, id)
		}
	}
	return changed
}

// suggestionsChanged is the "suggestions changed" error: which ids are
// missing (why) and the day's current suggestions, one per line. verb is
// the tool's action ("accept", "dismiss"): what did not happen, and what
// to do again with the current ids.
func (s *Server) suggestionsChanged(ctx context.Context, dm model.DayModel, missing []string, why, verb string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "suggestions %s are %s; nothing was %sed.\n", strings.Join(missing, ", "), why, verb)
	cat, err := s.catalog(ctx)
	if err != nil {
		return err
	}
	loc, err := zoneOfDay(dm)
	if err != nil {
		return err
	}
	sh := shaper{cat: cat, loc: loc}
	if len(dm.Proposals) == 0 {
		b.WriteString("The day has no current suggestions.")
	} else {
		b.WriteString("Current suggestions:\n")
		for _, p := range dm.Proposals {
			so := sh.suggestion(p, false)
			project := "needs a project"
			if so.Project != nil {
				project = "project " + cmp.Or(so.Project.Code, so.Project.ID)
				if so.Task != nil {
					project += ", task " + cmp.Or(so.Task.Code, so.Task.ID)
				}
			}
			fmt.Fprintf(&b, "- id %s, %s to %s (%d min), %s, %q\n", so.ID, so.Start, so.End, so.Minutes, project, so.Description)
		}
	}
	b.WriteString(hintRefetch + " and " + verb + " by the current ids")
	return errorf(b.String())
}

// cleanList trims ids and drops empty and repeated ones, keeping order.
func cleanList(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// --- dismiss_suggestions ---------------------------------------------------

type dismissIn struct {
	Date          string   `json:"date,omitempty" jsonschema:"Local day, YYYY-MM-DD (default: today)"`
	SuggestionIDs []string `json:"suggestion_ids" jsonschema:"Ids of the suggestions to dismiss (from get_day), or to restore (dismissed_suggestion_ids)"`
	Restore       bool     `json:"restore,omitempty" jsonschema:"Show the dismissed suggestions again instead of dismissing"`
}

func (s *Server) dismissSuggestions(ctx context.Context, in dismissIn) (any, error) {
	date, err := s.dateOrToday(ctx, "date", in.Date)
	if err != nil {
		return nil, err
	}
	ids := cleanList(in.SuggestionIDs)
	if len(ids) == 0 {
		return nil, errorf("suggestion_ids is empty; get_day lists the suggestions (and dismissed_suggestion_ids)")
	}
	// The API records any id, so check them against the day first: an id
	// from another day (date defaults to today) or a made-up one would
	// otherwise "succeed" and change nothing the user can see. An approved
	// day is left to the API, which refuses it (423).
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	// Ids already in the asked-for state are left alone (the tool is
	// idempotent): a dismissed id is no longer among the suggestions, and a
	// restored one is no longer among the dismissed.
	var current []string
	for _, p := range dm.Proposals {
		current = append(current, p.ID)
	}
	op, state := "/dismiss", "dismissed"
	done, todo := partition(ids, dm.DismissedProposalIDs)
	if in.Restore {
		op, state = "/undismiss", "shown (not dismissed)"
		todo, done = partition(ids, dm.DismissedProposalIDs)
		var unknown []string
		for _, id := range done {
			if !slices.Contains(current, id) {
				unknown = append(unknown, id)
			}
		}
		if len(unknown) > 0 && dm.Status != model.DayApproved {
			return nil, errorf(fmt.Sprintf("suggestions %s are not dismissed on %s; nothing was restored.\n%s\n%s",
				strings.Join(unknown, ", "), date, idList("Dismissed suggestions", dm.DismissedProposalIDs), hintRefetch))
		}
	} else if missing := notIn(todo, current); len(missing) > 0 && dm.Status != model.DayApproved {
		return nil, s.suggestionsChanged(ctx, dm, missing, "not current suggestions of "+date.String(), "dismiss")
	}
	note := ""
	if len(done) > 0 {
		note = fmt.Sprintf("suggestions %s are already %s; nothing to do for them.", strings.Join(done, ", "), state)
	}
	if len(todo) == 0 {
		return unchanged(dm, note), nil
	}
	doc, err := s.command(ctx, http.MethodPost, "/api/days/"+date.String()+op, nil, map[string]any{"proposal_ids": todo})
	if err != nil {
		return nil, writeErr(err)
	}
	return s.writeResult(ctx, doc, note), nil
}

// partition splits ids into those in set and the rest, keeping order.
func partition(ids, set []string) (in, out []string) {
	for _, id := range ids {
		if slices.Contains(set, id) {
			in = append(in, id)
		} else {
			out = append(out, id)
		}
	}
	return in, out
}

// unchanged is the result of a call that had nothing to do: no write, no
// correlation id, the day as it is, and note saying why.
func unchanged(dm model.DayModel, note string) writeOut {
	n := daymodel.Unresolved(dm)
	return writeOut{Entries: []entryOut{}, DeletedEntryIDs: []string{},
		Days: []writeDayOut{{Date: dm.Date.String(), Status: string(dm.Status), Unresolved: &n}}, Note: note}
}

// notIn returns the ids that are not in set.
func notIn(ids, set []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(set, id) {
			out = append(out, id)
		}
	}
	return out
}

// idList lists ids under a heading, one per line, or says there are none.
func idList(heading string, ids []string) string {
	if len(ids) == 0 {
		return heading + ": none."
	}
	return heading + ":\n- " + strings.Join(ids, "\n- ")
}

// --- create_entry ----------------------------------------------------------

type createEntryIn struct {
	Date        string `json:"date" jsonschema:"Local day the times are on, YYYY-MM-DD"`
	Start       string `json:"start" jsonschema:"Start: HH:MM on date (local), or RFC 3339"`
	End         string `json:"end" jsonschema:"End: HH:MM on date (local; 24:00 is midnight), or RFC 3339"`
	Project     string `json:"project,omitempty" jsonschema:"Project id or code (list_projects); leave out for an entry that still needs a project"`
	Task        string `json:"task,omitempty" jsonschema:"Task id or code within the project"`
	Description string `json:"description,omitempty" jsonschema:"What the time was spent on"`
	Billable    *bool  `json:"billable,omitempty" jsonschema:"Billable (default: the project's billable default)"`
}

// createBody is the createEntry request.
type createBody struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	ProjectID   string    `json:"project_id,omitempty"`
	TaskID      string    `json:"task_id,omitempty"`
	Description string    `json:"description,omitempty"`
	Billable    *bool     `json:"billable,omitempty"`
}

// parseSpan parses a start and end on date in loc.
func parseSpan(date model.LocalDate, start, end string, loc *time.Location) (time.Time, time.Time, error) {
	st, err := parseTimeOn("start", start, date, loc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	en, err := parseTimeOn("end", end, date, loc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return st, en, nil
}

// projectTask resolves optional project and task inputs to ids.
func (s *Server) projectTask(ctx context.Context, project, task string) (string, string, error) {
	if strings.TrimSpace(project) == "" {
		if strings.TrimSpace(task) != "" {
			return "", "", errorf("task needs a project; give project too")
		}
		return "", "", nil
	}
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(task) == "" {
		return p.ID, "", nil
	}
	t, err := s.resolveTask(ctx, p, task)
	if err != nil {
		return "", "", err
	}
	return p.ID, t.ID, nil
}

func (s *Server) createEntry(ctx context.Context, in createEntryIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	loc, err := s.dayZone(ctx, date) // HH:MM resolves as in update_entry; a zone-unknown 409 passes through without the refetch hint
	if err != nil {
		return nil, err
	}
	st, en, err := parseSpan(date, in.Start, in.End, loc)
	if err != nil {
		return nil, err
	}
	pid, tid, err := s.projectTask(ctx, in.Project, in.Task)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, http.MethodPost, "/api/entries", createBody{Start: st, End: en, ProjectID: pid, TaskID: tid,
		Description: in.Description, Billable: in.Billable})
}

// --- update_entry ----------------------------------------------------------

type updateEntryIn struct {
	Date            string  `json:"date" jsonschema:"Local day of the entry, YYYY-MM-DD"`
	EntryID         string  `json:"entry_id" jsonschema:"Entry id (from get_day)"`
	ExpectedVersion *int64  `json:"expected_version,omitempty" jsonschema:"The entry version you last saw (get_day); default: the current version"`
	Start           *string `json:"start,omitempty" jsonschema:"New start: HH:MM on date (local), or RFC 3339"`
	End             *string `json:"end,omitempty" jsonschema:"New end: HH:MM on date (local; 24:00 is midnight), or RFC 3339"`
	Project         *string `json:"project,omitempty" jsonschema:"Project id or code to assign; \"\" clears the project"`
	Task            *string `json:"task,omitempty" jsonschema:"Task id or code within the (new) project; \"\" clears the task"`
	Description     *string `json:"description,omitempty" jsonschema:"New description"`
	Billable        *bool   `json:"billable,omitempty" jsonschema:"New billable flag"`
}

func (s *Server) updateEntry(ctx context.Context, in updateEntryIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	e, err := entryOn(dm, in.EntryID)
	if err != nil {
		return nil, err
	}
	v, err := expectedOr(in.ExpectedVersion, e)
	if err != nil {
		return nil, err
	}
	loc, err := zoneOfDay(dm)
	if err != nil {
		return nil, err
	}
	// A map, so an absent field stays absent and a cleared id is a JSON
	// null (patchEntry: absent is unchanged, null clears).
	body := map[string]any{"expected_version": v}
	if in.Start != nil {
		t, err := parseTimeOn("start", *in.Start, date, loc)
		if err != nil {
			return nil, err
		}
		body["start"] = t
	}
	if in.End != nil {
		t, err := parseTimeOn("end", *in.End, date, loc)
		if err != nil {
			return nil, err
		}
		body["end"] = t
	}
	projectID := e.ProjectID
	if in.Project != nil {
		if strings.TrimSpace(*in.Project) == "" {
			projectID = ""
			body["project_id"] = nil
		} else {
			p, err := s.resolveProject(ctx, *in.Project)
			if err != nil {
				return nil, err
			}
			projectID = p.ID
			body["project_id"] = p.ID
		}
		if in.Task == nil && projectID != e.ProjectID && e.TaskID != "" {
			body["task_id"] = nil // the old task belongs to the old project
		}
	}
	if in.Task != nil {
		switch {
		case strings.TrimSpace(*in.Task) == "":
			body["task_id"] = nil
		case projectID == "":
			return nil, errorf("task needs a project, and the entry has none; give project too")
		default:
			cat, err := s.catalog(ctx)
			if err != nil {
				return nil, err
			}
			p, ok := cat.projects[projectID]
			if !ok {
				return nil, errorf(fmt.Sprintf("the entry's project %s is not in the catalog; give project too", projectID))
			}
			t, err := s.resolveTask(ctx, p, *in.Task)
			if err != nil {
				return nil, err
			}
			body["task_id"] = t.ID
		}
	}
	if in.Description != nil {
		body["description"] = *in.Description
	}
	if in.Billable != nil {
		body["billable"] = *in.Billable
	}
	if len(body) == 1 {
		return nil, errorf("nothing to change: give start, end, project, task, description or billable")
	}
	return s.write(ctx, http.MethodPatch, "/api/entries/"+pathEscape(e.ID), body)
}

// --- split_entry -----------------------------------------------------------

type splitEntryIn struct {
	Date            string `json:"date" jsonschema:"Local day of the entry, YYYY-MM-DD"`
	EntryID         string `json:"entry_id" jsonschema:"Entry id (from get_day)"`
	At              string `json:"at" jsonschema:"Where to cut, strictly inside the entry: HH:MM on date (local), or RFC 3339"`
	ExpectedVersion *int64 `json:"expected_version,omitempty" jsonschema:"The entry version you last saw (get_day); default: the current version"`
}

func (s *Server) splitEntry(ctx context.Context, in splitEntryIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	e, err := entryOn(dm, in.EntryID)
	if err != nil {
		return nil, err
	}
	v, err := expectedOr(in.ExpectedVersion, e)
	if err != nil {
		return nil, err
	}
	loc, err := zoneOfDay(dm)
	if err != nil {
		return nil, err
	}
	at, err := parseTimeOn("at", in.At, date, loc)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, http.MethodPost, "/api/entries/"+pathEscape(e.ID)+"/split", map[string]any{"expected_version": v, "at": at})
}

// --- merge_entries and delete_entries ----------------------------------------

type entryIDsIn struct {
	Date     string   `json:"date" jsonschema:"Local day of the entries, YYYY-MM-DD"`
	EntryIDs []string `json:"entry_ids" jsonschema:"Entry ids (from get_day)"`
}

// multi runs a multi-entry command with the entries' current versions.
func (s *Server) multi(ctx context.Context, in entryIDsIn, least int, path string) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	if n := len(cleanList(in.EntryIDs)); n < least {
		return nil, errorf(fmt.Sprintf("entry_ids needs at least %d different entries (got %d); get_day lists the day's entries", least, n))
	}
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	ids, vs, err := versionsOf(dm, cleanList(in.EntryIDs))
	if err != nil {
		return nil, err
	}
	return s.write(ctx, http.MethodPost, path, map[string]any{"entry_ids": ids, "expected_versions": vs})
}

func (s *Server) mergeEntries(ctx context.Context, in entryIDsIn) (any, error) {
	return s.multi(ctx, in, 2, "/api/entries/merge")
}

func (s *Server) deleteEntries(ctx context.Context, in entryIDsIn) (any, error) {
	return s.multi(ctx, in, 1, "/api/entries/delete")
}

// --- fill_gap and unmark_gap -------------------------------------------------

type fillGapIn struct {
	Date        string `json:"date" jsonschema:"Local day of the gap, YYYY-MM-DD"`
	Start       string `json:"start" jsonschema:"Start: HH:MM on date (local), or RFC 3339"`
	End         string `json:"end" jsonschema:"End: HH:MM on date (local; 24:00 is midnight), or RFC 3339"`
	As          string `json:"as" jsonschema:"project (book it as an entry), break, personal, non_billable or unknown (acknowledge it as unaccounted)"`
	Project     string `json:"project,omitempty" jsonschema:"as project only: project id or code"`
	Task        string `json:"task,omitempty" jsonschema:"as project only: task id or code within the project"`
	Description string `json:"description,omitempty" jsonschema:"as project only: the entry's description"`
}

// gapKinds maps fill_gap's as to a gap mark kind.
var gapKinds = map[string]model.GapKind{
	"break": model.GapBreak, "personal": model.GapPersonal, "non_billable": model.GapNonBillable, "unknown": model.GapUnknownAck,
}

func (s *Server) fillGap(ctx context.Context, in fillGapIn) (any, error) {
	as := strings.TrimSpace(in.As)
	kind, isMark := gapKinds[as]
	if !isMark && as != "project" {
		return nil, errorf(fmt.Sprintf("as %q is not project, break, personal, non_billable or unknown", in.As))
	}
	if isMark && (in.Project != "" || in.Task != "" || in.Description != "") {
		return nil, errorf("project, task and description apply only to as project; a gap mark has none")
	}
	if !isMark && strings.TrimSpace(in.Project) == "" {
		return nil, errorf("as project needs project (an id or code from list_projects)")
	}
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	loc, err := s.dayZone(ctx, date) // HH:MM resolves as in update_entry; a zone-unknown 409 passes through without the refetch hint
	if err != nil {
		return nil, err
	}
	st, en, err := parseSpan(date, in.Start, in.End, loc)
	if err != nil {
		return nil, err
	}
	if isMark {
		return s.write(ctx, http.MethodPost, "/api/gaps", map[string]any{"date": date, "start": st, "end": en, "kind": kind})
	}
	pid, tid, err := s.projectTask(ctx, in.Project, in.Task)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, http.MethodPost, "/api/entries", createBody{Start: st, End: en, ProjectID: pid, TaskID: tid, Description: in.Description})
}

type unmarkGapIn struct {
	GapID string `json:"gap_id" jsonschema:"The gap mark's gap_id (get_day gap_marks, or fill_gap's result)"`
}

func (s *Server) unmarkGap(ctx context.Context, in unmarkGapIn) (any, error) {
	id := strings.TrimSpace(in.GapID)
	if id == "" {
		return nil, errorf("gap_id is empty; get_day lists gap_marks with their gap_id")
	}
	return s.write(ctx, http.MethodDelete, "/api/gaps/"+pathEscape(id), nil)
}

// --- resolve_conflict --------------------------------------------------------

// candidateIn names one of a conflict's candidates. Empty fields match any
// candidate; the fields given must pick exactly one.
type candidateIn struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"The candidate's project id (or code)"`
	TaskID    string `json:"task_id,omitempty" jsonschema:"The candidate's task id (or code)"`
	Billable  *bool  `json:"billable,omitempty" jsonschema:"The candidate's billable flag"`
	RuleID    string `json:"rule_id,omitempty" jsonschema:"The candidate's rule_id (tells candidates of equal project apart)"`
}

type resolveConflictIn struct {
	Date         string       `json:"date" jsonschema:"Local day of the conflict, YYYY-MM-DD"`
	ConflictID   string       `json:"conflict_id" jsonschema:"Conflict id (from get_day)"`
	Action       string       `json:"action" jsonschema:"give, split_even, ignore or unignore"`
	EntryID      string       `json:"entry_id,omitempty" jsonschema:"give, overlap conflict: the entry that keeps the overlapping time"`
	CandidateID  string       `json:"candidate_id,omitempty" jsonschema:"give, other conflicts: the candidate_id from get_day"`
	CandidateIDs []string     `json:"candidate_ids,omitempty" jsonschema:"split_even: the candidate IDs you reviewed in get_day, in any order"`
	Candidate    *candidateIn `json:"candidate,omitempty" jsonschema:"give, legacy selector: filters that match exactly one candidate when candidate_id is omitted"`
}

func (s *Server) resolveConflict(ctx context.Context, in resolveConflictIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(in.ConflictID)
	if id == "" {
		return nil, errorf("conflict_id is empty; get_day lists the day's conflicts")
	}
	base := "/api/days/" + date.String() + "/conflicts/" + pathEscape(id)
	entryID := strings.TrimSpace(in.EntryID)
	candidateID := strings.TrimSpace(in.CandidateID)
	action := strings.TrimSpace(in.Action)
	if action != "give" && (entryID != "" || candidateID != "" || in.Candidate != nil) {
		return nil, errorf("entry_id, candidate_id and candidate apply only to action give")
	}
	if action != "split_even" && in.CandidateIDs != nil {
		return nil, errorf("candidate_ids applies only to action split_even")
	}
	switch action {
	case "ignore", "unignore":
		// Check the day first to report the current and already-ignored IDs.
		dm, err := s.loadDay(ctx, date)
		if err != nil {
			return nil, err
		}
		// Already in the asked-for state: nothing to do (an ignored conflict
		// is no longer among the conflicts, an unignored one no longer among
		// the ignored).
		ignored := slices.Contains(dm.IgnoredConflictIDs, id)
		isCurrent := slices.ContainsFunc(dm.Conflicts, func(c model.Conflict) bool { return c.ID == id })
		if action == "ignore" && ignored {
			return unchanged(dm, "conflict "+id+" is already ignored; nothing to do."), nil
		}
		if action == "unignore" && !ignored && isCurrent {
			return unchanged(dm, "conflict "+id+" is already shown (not ignored); nothing to do."), nil
		}
		if action == "unignore" && !ignored {
			return nil, errorf(fmt.Sprintf("conflict %s is not ignored on %s; nothing changed.\n%s\n%s",
				id, date, idList("Ignored conflicts", dm.IgnoredConflictIDs), hintRefetch))
		}
		if action == "ignore" && !isCurrent {
			ids := make([]string, 0, len(dm.Conflicts))
			for _, c := range dm.Conflicts {
				ids = append(ids, c.ID+" ("+string(c.Kind)+")")
			}
			return nil, errorf(fmt.Sprintf("conflict %s is not a current conflict of %s; nothing was ignored.\n%s\n%s",
				id, date, idList("Current conflicts", ids), hintRefetch))
		}
		return s.write(ctx, http.MethodPost, base+"/"+action, nil)
	case "split_even":
		body := map[string]any{"resolution": "split_even"}
		if in.CandidateIDs != nil {
			body["candidate_ids"] = in.CandidateIDs
		}
		return s.write(ctx, http.MethodPost, base+"/resolve", body)
	case "give":
	default:
		return nil, errorf(fmt.Sprintf("action %q is not give, split_even, ignore or unignore", in.Action))
	}
	switch {
	case entryID != "" && (candidateID != "" || in.Candidate != nil):
		return nil, errorf("give takes entry_id for an overlap or a candidate selector for other conflicts")
	case entryID != "":
		return s.write(ctx, http.MethodPost, base+"/resolve", map[string]any{"resolution": "give", "entry_id": entryID})
	case candidateID != "":
		return s.write(ctx, http.MethodPost, base+"/resolve", map[string]any{"resolution": "give", "candidate_id": candidateID})
	case in.Candidate == nil:
		return nil, errorf("give needs entry_id (an overlap conflict), candidate_id from get_day, or legacy candidate filters")
	}
	dm, err := s.loadDay(ctx, date)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(dm.Conflicts, func(c model.Conflict) bool { return c.ID == id })
	if i < 0 {
		return nil, errorf(fmt.Sprintf("conflict %s is not a current conflict of %s (resolved, ignored or changed since); %s", id, date, hintRefetch))
	}
	cat, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	k, err := pickCandidate(cat, dm.Conflicts[i], *in.Candidate)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, http.MethodPost, base+"/resolve", giveCandidateBody(k))
}

func giveCandidateBody(k model.ConflictCandidate) map[string]any {
	if k.CandidateID != "" {
		return map[string]any{"resolution": "give", "candidate_id": k.CandidateID}
	}
	// Older daemons identify a candidate by its full key and matching rule.
	body := map[string]any{"resolution": "give", "key": k.Key}
	if k.RuleID != "" {
		body["rule_id"] = k.RuleID
	}
	return body
}

// pickCandidate finds the one candidate of c that in names.
func pickCandidate(cat *catalog, c model.Conflict, in candidateIn) (model.ConflictCandidate, error) {
	if len(c.Candidates) == 0 {
		return model.ConflictCandidate{}, errorf(fmt.Sprintf("conflict %s (%s) has no candidates to give the time to; use entry_id for an overlap, or ignore it", c.ID, c.Kind))
	}
	if in.ProjectID == "" && in.TaskID == "" && in.Billable == nil && in.RuleID == "" {
		return model.ConflictCandidate{}, errorf("candidate is empty; copy project_id (and task_id, billable or rule_id) from one of the conflict's candidates")
	}
	idOrCode := func(want, id, code string) bool {
		want = strings.TrimSpace(want)
		return want == "" || strings.EqualFold(want, id) || (code != "" && strings.EqualFold(want, code))
	}
	var hits []model.ConflictCandidate
	for _, k := range c.Candidates {
		if idOrCode(in.ProjectID, k.Key.ProjectID, cat.projects[k.Key.ProjectID].Code) &&
			idOrCode(in.TaskID, k.Key.TaskID, cat.tasks[k.Key.TaskID].Code) &&
			(in.Billable == nil || *in.Billable == k.Key.Billable) &&
			(in.RuleID == "" || strings.TrimSpace(in.RuleID) == k.RuleID) {
			hits = append(hits, k)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	list := c.Candidates
	why := "matches none of"
	if len(hits) > 1 {
		list, why = hits, "matches more than one of"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "candidate %s the candidates of conflict %s; give the fields that pick one:", why, c.ID)
	for _, k := range list {
		p := cmp.Or(cat.projects[k.Key.ProjectID].Code, k.Key.ProjectID, "(none)")
		fmt.Fprintf(&b, "\n- project_id %s (%s)", cmp.Or(k.Key.ProjectID, `""`), p)
		if k.Key.TaskID != "" {
			fmt.Fprintf(&b, ", task_id %s (%s)", k.Key.TaskID, cmp.Or(cat.tasks[k.Key.TaskID].Code, k.Key.TaskID))
		}
		fmt.Fprintf(&b, ", billable %t", k.Key.Billable)
		if k.RuleID != "" {
			fmt.Fprintf(&b, ", rule_id %s", k.RuleID)
		}
		if k.Label != "" {
			fmt.Fprintf(&b, ", %q", k.Label)
		}
	}
	return model.ConflictCandidate{}, errorf(b.String())
}

// --- undo ------------------------------------------------------------------

type undoIn struct {
	CorrelationID string `json:"correlation_id" jsonschema:"The correlation_id a write tool returned"`
	Redo          bool   `json:"redo,omitempty" jsonschema:"Redo the undone write instead of undoing it"`
}

func (s *Server) undo(ctx context.Context, in undoIn) (any, error) {
	id := strings.TrimSpace(in.CorrelationID)
	if id == "" {
		return nil, errorf("correlation_id is empty; every write tool returns one")
	}
	path := "/api/undo"
	if in.Redo {
		path = "/api/redo"
	}
	// A 409 (already undone, not undone, superseded) is passed through as
	// the API words it: refetching the day does not change it.
	doc, err := s.command(ctx, http.MethodPost, path, nil, map[string]any{"correlation_id": id})
	if err != nil {
		return nil, err
	}
	return s.writeResult(ctx, doc, ""), nil
}

// --- export ----------------------------------------------------------------

type exportIn struct {
	From   string `json:"from" jsonschema:"First local day, YYYY-MM-DD"`
	To     string `json:"to" jsonschema:"Last local day (inclusive), YYYY-MM-DD"`
	Format string `json:"format" jsonschema:"csv or json"`
}

// exportDoc is the exportEntries response (internal/api/catalog
// ExportResult).
type exportDoc struct {
	Exporter        string            `json:"exporter"`
	Artifact        string            `json:"artifact"`
	EntryIDs        []string          `json:"entry_ids"`
	Days            []model.LocalDate `json:"days"`
	Skipped         []model.LocalDate `json:"skipped"`
	AlreadyExported []model.LocalDate `json:"already_exported"`
	Reused          bool              `json:"reused"`
	// Content is the file's text; the tool returns the path, not this.
	Content string `json:"content"`
}

type exportOut struct {
	File            string   `json:"file"`
	Format          string   `json:"format"`
	Entries         int      `json:"entries"`
	Days            []string `json:"days"`
	Skipped         []string `json:"skipped"`
	AlreadyExported []string `json:"already_exported"`
	Reused          bool     `json:"reused"`
}

func (s *Server) export(ctx context.Context, in exportIn) (any, error) {
	from, err := parseDate("from", in.From)
	if err != nil {
		return nil, err
	}
	to, err := parseDate("to", in.To)
	if err != nil {
		return nil, err
	}
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format != "csv" && format != "json" {
		return nil, errorf(fmt.Sprintf("format %q is not csv or json", in.Format))
	}
	var doc exportDoc
	if _, err := s.conn.do(ctx, http.MethodPost, "/api/export", nil, map[string]any{"from": from, "to": to, "format": format}, &doc); err != nil {
		return nil, writeErr(err)
	}
	dates := func(ds []model.LocalDate) []string {
		out := make([]string, len(ds))
		for i, d := range ds {
			out[i] = d.String()
		}
		return out
	}
	return exportOut{File: doc.Artifact, Format: format, Entries: len(doc.EntryIDs), Days: dates(doc.Days), Skipped: dates(doc.Skipped),
		AlreadyExported: dates(doc.AlreadyExported), Reused: doc.Reused}, nil
}

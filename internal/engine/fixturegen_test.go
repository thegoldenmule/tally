package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/spool"
)

// The WP C day scenarios (every scenario except the three C5 ones) are
// generated from the specs in fixturespecs_test.go:
//
//	go test ./internal/engine -run TestGenerateFixtures -gen-fixtures
//	go test ./internal/engine -update
//
// The generator builds each hook event from a real C0-derived spool record
// (the C5 scenarios' and testdata/fixtures/hooks/spool's), overrides the
// scenario-specific fields the same way the C5 fixtures were built (README
// "How the spool records were built"), validates it with spool.Parse,
// derives inputs.json with deriveInputs (the README rules), and writes
// scenario.json with expected = "pending". -update then writes the goldens.
var genFixtures = flag.Bool("gen-fixtures", false, "regenerate the WP C day scenarios from fixturespecs_test.go")

const hooksSpoolDir = "../../testdata/fixtures/hooks/spool"

// Known repositories of the generated scenarios: root → branch.
var genRepos = map[string]string{
	"/Users/me/src/acme-api":  "feature/ABC-123",
	"/Users/me/src/acme-web":  "main",
	"/Users/me/src/acme-docs": "docs/DOC-42",
}

const (
	apiRoot     = "/Users/me/src/acme-api"
	apiNested   = apiRoot + "/.claude/worktrees/agent-a"
	apiExternal = "/Users/me/worktrees/api-release"
	webRoot     = "/Users/me/src/acme-web"
	docsRoot    = "/Users/me/src/acme-docs"
	notesDir    = "/Users/me/notes"
)

// genSession is one Claude Code session of a generated scenario.
type genSession struct {
	alias    string
	startDir string
	headless bool
	cwd      string
	prompt   string // current prompt id
	nPrompts int
}

type genEvent struct {
	at   time.Time
	s    *genSession
	hook string
	cwd  string
	file string // PostToolUse file path ("" = a Bash call)
	x    string // source | reason | notification_type
	pid  string // prompt id at the time of the event ("" before the first prompt)
}

// genSpec describes one generated scenario.
type genSpec struct {
	name, desc string
	date       string
	tz         string
	settings   map[string]any
	// base is the UTC date that "HH:MM:SS" times refer to (default date).
	base   string
	events func(b *builder)
	// copySpool copies the spool records (and extra.json) of another scenario
	// instead of building events.
	copySpool string
	extra     extraFile
	// post may set dismissed proposal or ignored conflict ids from a first
	// engine run over the inputs.
	post func(dm model.DayModel, in *model.Inputs)
}

type extraFile struct {
	WorktreeLinks []model.WorktreeLink       `json:"worktree_links,omitempty"`
	Meetings      []model.CalendarOccurrence `json:"meetings"`
	Commits       []model.Commit             `json:"commits"`
	Entries       []model.Entry              `json:"entries"`
	GapMarks      []model.GapMark            `json:"gap_marks"`
	Rules         []model.Rule               `json:"rules"`
	Catalog       model.Catalog              `json:"catalog"`
	Suspended     []model.Interval           `json:"suspended"`
}

// builder records the hook events of a scenario.
type builder struct {
	t      testing.TB
	name   string
	base   string
	now    time.Time
	events []genEvent
	codex  []genCodexEvent
}

// at sets the time of the next events: "HH:MM:SS[.fff]" on the base UTC
// date, or a full RFC 3339 instant.
func (b *builder) at(s string) *builder {
	if !strings.Contains(s, "T") {
		s = b.base + "T" + s + "Z"
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		b.t.Fatal(err)
	}
	b.now = t.UTC()
	return b
}

func (b *builder) session(alias, dir string, headless bool) *genSession {
	return &genSession{alias: alias, startDir: dir, cwd: dir, headless: headless}
}

func (b *builder) add(s *genSession, hook string, mod func(e *genEvent)) *builder {
	e := genEvent{at: b.now, s: s, hook: hook, cwd: s.cwd, pid: s.prompt}
	if mod != nil {
		mod(&e)
	}
	b.events = append(b.events, e)
	return b
}

func (b *builder) start(s *genSession, source string) *builder {
	return b.add(s, "SessionStart", func(e *genEvent) { e.x = source })
}

func (b *builder) prompt(s *genSession) *builder {
	s.nPrompts++
	s.prompt = uuidOf(b.name, s.alias, "prompt", fmt.Sprint(s.nPrompts))
	return b.add(s, "UserPromptSubmit", nil)
}

// tool records a PostToolUse (Read of file, or a Bash call when file is "").
func (b *builder) tool(s *genSession, file string) *builder {
	return b.add(s, "PostToolUse", func(e *genEvent) { e.file = file })
}

func (b *builder) toolFailure(s *genSession) *builder { return b.add(s, "PostToolUseFailure", nil) }

func (b *builder) subagent(s *genSession, stop bool) *builder {
	if stop {
		return b.add(s, "SubagentStop", nil)
	}
	return b.add(s, "SubagentStart", nil)
}

func (b *builder) stop(s *genSession) *builder        { return b.add(s, "Stop", nil) }
func (b *builder) stopFailure(s *genSession) *builder { return b.add(s, "StopFailure", nil) }
func (b *builder) idle(s *genSession) *builder {
	return b.add(s, "Notification", func(e *genEvent) { e.x = "idle_prompt" })
}
func (b *builder) end(s *genSession, reason string) *builder {
	return b.add(s, "SessionEnd", func(e *genEvent) { e.x = reason })
}

// uuidOf returns a deterministic UUID-shaped id.
func uuidOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

// ulidAt returns a deterministic ULID whose time part is t.
func ulidAt(t time.Time, seed ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(seed, "\x00")))
	return ulid.MustNew(ulid.Timestamp(t), bytes.NewReader(sum[:10])).String()
}

// fixID is a deterministic ULID for catalog, rule, entry and gap mark ids.
func fixID(seed string) string {
	return ulidAt(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC), "fixture-id", seed)
}

func templatePath(e genEvent) string {
	c5 := func(scn, f string) string { return filepath.Join(daysDir, scn, "spool", f) }
	switch e.hook {
	case "SessionStart":
		if e.s.headless {
			return c5("two-parallel-repos", "028.json")
		}
		return c5("single-repo", "001.json")
	case "UserPromptSubmit":
		if e.s.headless {
			return c5("two-parallel-repos", "029.json")
		}
		return c5("single-repo", "002.json")
	case "PostToolUse":
		if e.file != "" {
			return c5("single-repo", "003.json")
		}
		return c5("single-repo", "005.json")
	case "PostToolUseFailure":
		return c5("single-repo", "012.json")
	case "Stop":
		return c5("single-repo", "006.json")
	case "StopFailure":
		return filepath.Join(hooksSpoolDir, "StopFailure.authentication_failed.json")
	case "Notification":
		return c5("single-repo", "015.json")
	case "SessionEnd":
		return c5("single-repo", "025.json")
	case "SubagentStart":
		return filepath.Join(hooksSpoolDir, "SubagentStart.Explore.json")
	case "SubagentStop":
		return filepath.Join(hooksSpoolDir, "SubagentStop.Explore.json")
	}
	panic("no template for " + e.hook)
}

func encodeDir(dir string) string { return strings.ReplaceAll(dir, "/", "-") }

func gitFor(cwd string) *spool.Git {
	for _, checkout := range []struct{ root, branch string }{
		{apiNested, "ui/block-popovers"},
		{apiExternal, "release/1"},
	} {
		if cwd == checkout.root || strings.HasPrefix(cwd, checkout.root+"/") {
			return &spool.Git{RepoRoot: checkout.root, Branch: checkout.branch}
		}
	}
	for root, branch := range genRepos {
		if cwd == root || strings.HasPrefix(cwd, root+"/") {
			return &spool.Git{RepoRoot: root, Branch: branch}
		}
	}
	return nil
}

// record renders event i of a scenario as a spool record.
func (b *builder) record(i int, e genEvent) *spool.Record {
	data, err := os.ReadFile(templatePath(e))
	if err != nil {
		b.t.Fatal(err)
	}
	tpl, err := spool.Parse(data)
	if err != nil {
		b.t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(tpl.Payload, &p); err != nil {
		b.t.Fatal(err)
	}
	sid := uuidOf(b.name, e.s.alias, "session")
	seed := fmt.Sprint(b.name, i)
	p["session_id"] = sid
	p["transcript_path"] = "/Users/me/.claude/projects/" + encodeDir(e.s.startDir) + "/" + sid + ".jsonl"
	p["cwd"] = e.cwd
	if e.s.headless {
		delete(p, "scratchpad_dir")
	} else {
		p["scratchpad_dir"] = "/private/tmp/claude-501/" + encodeDir(e.s.startDir) + "/" + sid + "/scratchpad"
	}
	if e.pid != "" {
		p["prompt_id"] = e.pid
	} else {
		delete(p, "prompt_id")
	}
	if _, ok := p["tool_use_id"]; ok {
		p["tool_use_id"] = "toolu_01" + hex.EncodeToString([]byte(seed))[:22]
	}
	switch e.hook {
	case "PostToolUse":
		if e.file != "" {
			p["tool_input"] = map[string]any{"file_path": e.file}
		}
	case "SessionStart":
		p["source"] = e.x
	case "SessionEnd":
		p["reason"] = e.x
	case "Notification":
		p["notification_type"] = e.x
	case "SubagentStop":
		p["agent_transcript_path"] = "/Users/me/.claude/projects/" + encodeDir(e.s.startDir) + "/" + sid + "/subagents/agent-af96708f6baeed332.jsonl"
	}
	payload, err := json.Marshal(p)
	if err != nil {
		b.t.Fatal(err)
	}
	env := map[string]string{}
	for k, v := range tpl.Env {
		env[k] = v
	}
	env["CLAUDE_CODE_SESSION_ID"] = sid
	env["CLAUDE_PROJECT_DIR"] = e.s.startDir
	env["CLAUDE_CODE_SESSION_ATTENDED"], env["CLAUDE_CODE_ENTRYPOINT"] = "1", "cli"
	if e.s.headless {
		env["CLAUDE_CODE_SESSION_ATTENDED"], env["CLAUDE_CODE_ENTRYPOINT"] = "0", "sdk-cli"
	}
	ppid := 30000 + int(sha256.Sum256([]byte(sid))[0])*100
	env["CLAUDE_PID"] = fmt.Sprint(ppid)
	text := tpl.Text
	if e.hook == "UserPromptSubmit" {
		text = spool.Text{Prompt: fmt.Sprintf("%s: prompt %d of session %s", b.name, e.s.nPromptsAt(b, i), e.s.alias)}
	}
	r := &spool.Record{
		SpoolV: 1, ID: ulidAt(e.at, "spool", seed), ReceivedAt: e.at, HookVersion: tpl.HookVersion, PluginVersion: tpl.PluginVersion,
		OS: tpl.OS, PID: 40000 + i, PPID: ppid, Env: env, Git: gitFor(e.cwd), Payload: payload, Text: text,
	}
	out, err := json.Marshal(r)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := spool.Parse(out); err != nil {
		b.t.Fatalf("event %d (%s): %v", i, e.hook, err)
	}
	return r
}

// nPromptsAt is the 1-based number of the prompt event i within its session.
func (s *genSession) nPromptsAt(b *builder, i int) int {
	n := 0
	for j := 0; j <= i; j++ {
		if b.events[j].s == s && b.events[j].hook == "UserPromptSubmit" {
			n++
		}
	}
	return n
}

func writeJSON(t testing.TB, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, marshal(t, v), 0o644); err != nil {
		t.Fatal(err)
	}
}

// baseCatalog is the C5 catalog plus the docs project of the WP C scenarios.
func baseCatalog(t testing.TB) model.Catalog {
	var ex extraFile
	readJSON(t, filepath.Join(daysDir, "single-repo", "extra.json"), &ex)
	c := ex.Catalog
	c.Projects = append(c.Projects, model.Project{ID: "prj-acme-docs", ClientID: "cli-acme", Code: "ACME-DOCS", Name: "Acme Docs",
		BillableDefault: true, ExternalRefs: map[string]string{}})
	c.Tasks = append(c.Tasks, model.Task{ID: "tsk-internal-notes", ProjectID: "prj-internal", Code: "NOTES", Name: "Notes and planning",
		ExternalRefs: map[string]string{}})
	return c
}

func (x *extraFile) normalize() {
	x.Meetings = nonNil(x.Meetings)
	x.Commits = nonNil(x.Commits)
	x.Entries = nonNil(x.Entries)
	x.GapMarks = nonNil(x.GapMarks)
	x.Rules = nonNil(x.Rules)
	x.Suspended = nonNil(x.Suspended)
}

func generate(t *testing.T, sp genSpec) {
	dir := filepath.Join(daysDir, sp.name)
	old, _ := filepath.Glob(filepath.Join(dir, "spool", "*.json"))
	for _, f := range old {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Remove(filepath.Join(dir, "expected.json"))
	var recs []*spool.Record
	var codexRecs []codexRecord
	extra := sp.extra
	if sp.copySpool != "" {
		recs = readSpool(t, filepath.Join(daysDir, sp.copySpool))
		codexRecs = readCodex(t, filepath.Join(daysDir, sp.copySpool))
		readJSON(t, filepath.Join(daysDir, sp.copySpool, "extra.json"), &extra)
	} else {
		base := sp.base
		if base == "" {
			base = sp.date
		}
		b := &builder{t: t, name: sp.name, base: base}
		sp.events(b)
		slices.SortStableFunc(b.events, func(x, y genEvent) int { return x.at.Compare(y.at) })
		for i, e := range b.events {
			recs = append(recs, b.record(i, e))
		}
		slices.SortStableFunc(b.codex, func(x, y genCodexEvent) int { return x.at.Compare(y.at) })
		for i, e := range b.codex {
			codexRecs = append(codexRecs, b.codexRecord(i, e))
		}
		if len(extra.Catalog.Projects) == 0 {
			extra.Catalog = baseCatalog(t)
		}
	}
	extra.normalize()
	for i, r := range recs {
		writeJSON(t, filepath.Join(dir, "spool", fmt.Sprintf("%03d.json", i+1)), r)
	}
	writeCodex(t, dir, codexRecs)
	writeJSON(t, filepath.Join(dir, "extra.json"), extra)

	d := mergeDerived(deriveInputs(t, recs), deriveCodex(t, codexRecs), len(codexRecs) > 0)
	in := model.Inputs{
		Turns: d.Turns, Interactions: d.Interactions, Meetings: extra.Meetings, Commits: extra.Commits, WorktreeLinks: extra.WorktreeLinks,
		Suspended: extra.Suspended, Entries: extra.Entries, GapMarks: extra.GapMarks, Rules: extra.Rules,
		Catalog: extra.Catalog, Repos: d.Repos, DismissedProposalIDs: []string{}, IgnoredConflictIDs: []string{},
		Status: model.DayOpen,
	}
	settings := map[string]any{"timezone": sp.tz, "identity": map[string]any{"emails": []string{"me@example.com"}}}
	for k, v := range sp.settings {
		settings[k] = v
	}
	rawSettings, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if sp.post != nil {
		loc, err := time.LoadLocation(sp.tz)
		if err != nil {
			t.Fatal(err)
		}
		sp.post(Propose(model.MustParseLocalDate(sp.date), loc, in, effectiveSettings(t, rawSettings)), &in)
	}
	writeJSON(t, filepath.Join(dir, "inputs.json"), in)
	writeJSON(t, filepath.Join(dir, "scenario.json"), struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Date        string          `json:"date"`
		Timezone    string          `json:"timezone"`
		Settings    json.RawMessage `json:"settings"`
		Expected    string          `json:"expected"`
	}{sp.name, sp.desc, sp.date, sp.tz, rawSettings, "pending"})
	// A placeholder sample until -update copies the golden over it.
	writeJSON(t, filepath.Join(dir, "daymodel.sample.json"),
		Propose(model.MustParseLocalDate(sp.date), mustLoc(t, sp.tz), in, effectiveSettings(t, rawSettings)))
}

func mustLoc(t testing.TB, name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// TestGenerateFixtures regenerates the WP C scenarios when -gen-fixtures is set.
func TestGenerateFixtures(t *testing.T) {
	if !*genFixtures {
		t.Skip("run with -gen-fixtures to regenerate the WP C day scenarios")
	}
	for _, sp := range fixtureSpecs() {
		t.Run(sp.name, func(t *testing.T) { generate(t, sp) })
	}
}

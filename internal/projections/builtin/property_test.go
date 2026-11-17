package builtin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

var ctx = context.Background()

// gen produces random but well-formed event sequences over a small id
// universe, so events collide on the same rows: out-of-order times, patches
// of missing entries, deletes and restores, unknown versions and types.
type gen struct {
	r    *rand.Rand
	base time.Time
}

func (g *gen) pick(xs ...string) string { return xs[g.r.IntN(len(xs))] }
func (g *gen) at() time.Time            { return g.base.Add(time.Duration(g.r.IntN(8*3600)) * time.Second) }
func (g *gen) ptr(s string) *string     { return &s }
func (g *gen) maybe() bool              { return g.r.IntN(2) == 0 }

func (g *gen) hook() (string, any) {
	sess := g.pick("s1", "s2")
	roots := []string{"", "/src/api", "/src/web"}
	root := roots[g.r.IntN(len(roots))]
	h := events.ClaudeHookV1{
		HookEvent: g.pick("UserPromptSubmit", "UserPromptSubmit", "Stop", "StopFailure", "PostToolUse", "PostToolUseFailure",
			"SubagentStart", "SubagentStop", "SessionStart", "SessionEnd", "Notification", "PreCompact"),
		SessionID: sess, PromptID: g.pick("", "p1", "p2", "p3"), Cwd: g.pick("/src/api", "/src/api/sub", "/src/web", "/tmp"),
		RepoRoot: root, Source: g.pick("startup", "resume", "clear"), Reason: g.pick("other", "clear"),
		NotificationType: g.pick("idle_prompt", "permission_prompt", "auth_success"), AgentType: g.pick("", "Explore"),
		Entrypoint: g.pick("cli", "sdk-cli", ""), PluginVersion: g.pick("0.3.0", "0.4.0"), ReceivedAt: g.at(),
	}
	if root != "" {
		h.RepoID, h.Branch = model.RepoIDForRoot(root), g.pick("main", "feature/X-1")
	}
	if g.maybe() {
		h.FilePaths = []string{g.pick("/a.go", "/b.go", "/c.go")}
	}
	if g.maybe() {
		b := g.maybe()
		h.Attended = &b
	}
	return events.SessionStream(sess), h
}

// transcript is a backfilled transcript line (WP K) that collides with the
// hook events: same sessions and prompt ids, with and without a promptId.
func (g *gen) transcript() (string, any) {
	sess := g.pick("s1", "s2")
	return events.SessionStream(sess), events.ClaudeTranscriptSeenV1{
		SessionID: sess, UUID: fmt.Sprint("u", g.r.IntN(40)), Timestamp: g.at(), LineType: g.pick("user", "user", "assistant"),
		PromptID: g.pick("", "p1", "p2", "p3"), PromptSource: g.pick("", "typed", "sdk"), Cwd: g.pick("/src/api", "/tmp"),
		GitBranch: g.pick("", "main"), TranscriptPath: "/p/" + sess + ".jsonl",
	}
}

// codex is a Codex session-file line (wp/codex-projections): root and
// helper lines of two sessions over a few turn ids, user and other
// triggers, with and without a parent turn, cwd and originator.
func (g *gen) codex() (string, any) {
	root := g.pick("c1", "c2")
	c := events.CodexRolloutSeenV1{
		Kind: events.CodexRolloutKind(g.pick("session", "turn_started", "turn_started", "turn_completed", "turn_aborted",
			"cwd", "activity", "activity", "activity", "prompt")),
		ThreadID: root, RootThreadID: root, TurnID: g.pick("", "t1", "t2", "t3"), At: g.at(),
		Cwd: g.pick("", "/src/api", "/src/api/sub", "/src/web"), Trigger: g.pick("", "user", "user", "auto"),
		Originator: g.pick("", "codex-tui", "codex_exec"), CommandBlob: g.pick("", "b1"), RolloutPath: "/x/" + root + ".jsonl",
	}
	if g.r.IntN(4) == 0 {
		c.ThreadID, c.ParentThreadID, c.ThreadSource, c.ParentTurnID = root+"-h", root, "subagent", g.pick("", "t1", "t2")
	}
	if c.Cwd != "" && g.maybe() {
		c.RepoRoot = g.pick("/src/api", "/src/web")
		c.RepoID, c.Branch = model.RepoIDForRoot(c.RepoRoot), "main"
	}
	return events.CodexStream(root), c
}

func (g *gen) entry() (string, any) {
	id := g.pick("e1", "e2", "e3")
	s, e := g.at(), g.at()
	switch g.r.IntN(8) {
	case 0, 1:
		return events.EntryStream(id), events.EntryCreatedV1{Date: model.DateOf(s), Start: s, End: e, ProjectID: g.pick("", "p1"),
			Description: g.pick("a", "b"), Billable: g.maybe(), Origin: model.OriginUser}
	case 2:
		u := events.EntryUpdatedV1{}
		if g.maybe() {
			u.Start = &s
		}
		if g.maybe() {
			u.Description = g.ptr(g.pick("x", "y"))
		}
		if g.maybe() {
			b := g.maybe()
			u.Billable = &b
		}
		if g.maybe() {
			u.ProjectID = g.ptr("")
		}
		return events.EntryStream(id), u
	case 3:
		return events.EntryStream(id), events.EntrySplitV1{At: s, NewEntryID: "e9"}
	case 4:
		return events.EntryStream(id), events.EntryMergedV1{AbsorbedIDs: []string{"e2"}, Start: s, End: e}
	case 5:
		return events.EntryStream(id), events.EntryDeletedV1{Reason: "user"}
	case 6:
		return events.EntryStream(id), events.EntryRestoredV1{Reason: "undo"}
	default:
		return events.EntryStream(id), events.UndoAppliedV1{TargetCorrelationID: "c"}
	}
}

func (g *gen) day() (string, any) {
	d := events.DayStream(model.MustParseLocalDate(g.pick("2026-11-02", "2026-11-03")))
	gap := g.pick("g1", "g2")
	switch g.r.IntN(9) {
	case 0:
		return d, events.GapMarkedV1{GapID: gap, Start: g.at(), End: g.at(), Kind: model.GapBreak}
	case 1:
		return d, events.GapUnmarkedV1{GapID: gap}
	case 2:
		return d, events.DayApprovedV1{EntriesHash: g.pick("h1", "h2"), EntryIDs: []string{"e1"}}
	case 3:
		return d, events.DayReopenedV1{EntriesHash: "h3"}
	case 4:
		return d, events.ProposalDismissedV1{ProposalIDs: []string{g.pick("pa", "pb"), "pc"}}
	case 5:
		return d, events.ProposalUndismissedV1{ProposalIDs: []string{g.pick("pa", "pb")}}
	case 6:
		return d, events.ConflictIgnoredV1{ConflictID: g.pick("ca", "cb")}
	case 7:
		return d, events.ConflictUnignoredV1{ConflictID: g.pick("ca", "cb")}
	default:
		return d, events.ExportCompletedV1{Exporter: "csv", EntryIDs: []string{"e1"}, Artifact: "x.csv"}
	}
}

func (g *gen) catalog() (string, any) {
	id := g.pick("k1", "k2", "k3")
	refs := map[string]string{"bizinta": g.pick("1", "2")}
	switch g.r.IntN(12) {
	case 0:
		return events.CatalogStream(id), events.ClientCreatedV1{Code: "C", Name: g.pick("n1", "n2"), ExternalRefs: refs}
	case 1:
		u := events.ClientUpdatedV1{Name: g.ptr("upd")}
		if g.maybe() {
			e := map[string]string{}
			u.ExternalRefs = &e
		}
		return events.CatalogStream(id), u
	case 2:
		return events.CatalogStream(id), events.ClientArchivedV1{}
	case 3:
		return events.CatalogStream(id), events.ProjectCreatedV1{ClientID: "k1", Code: "P", Name: "p", BillableDefault: g.maybe()}
	case 4:
		return events.CatalogStream(id), events.ProjectUpdatedV1{Code: g.ptr("P2"), ExternalRefs: &refs}
	case 5:
		return events.CatalogStream(id), events.ProjectArchivedV1{}
	case 6:
		return events.CatalogStream(id), events.TaskCreatedV1{ProjectID: "k2", Code: "T", Name: "t"}
	case 7:
		b := g.maybe()
		return events.CatalogStream(id), events.TaskUpdatedV1{BillableDefault: &b}
	case 8:
		return events.CatalogStream(id), events.TaskArchivedV1{}
	case 9:
		return events.CatalogStream(id), events.ClientUnarchivedV1{}
	case 10:
		return events.CatalogStream(id), events.ProjectUnarchivedV1{}
	default:
		return events.CatalogStream(id), events.TaskUnarchivedV1{}
	}
}

func (g *gen) rule() (string, any) {
	id := g.pick("r1", "r2")
	r := model.Rule{Priority: g.r.IntN(3) * 100, Enabled: g.maybe(),
		Match: model.RuleMatch{Kind: model.MatchRepo, Value: g.pick("a", "b")}, Then: model.RuleThen{ProjectID: "p1"}}
	switch g.r.IntN(3) {
	case 0:
		return events.RuleStream(id), events.RuleCreatedV1{Rule: r}
	case 1:
		return events.RuleStream(id), events.RuleUpdatedV1{Rule: r}
	default:
		return events.RuleStream(id), events.RuleDeletedV1{}
	}
}

func (g *gen) other() (string, any) {
	switch g.r.IntN(4) {
	case 0:
		return events.SettingsStream, events.SettingsChangedV1{Key: g.pick("grid_minutes", "backups.daily_keep", "future.key"),
			Value: json.RawMessage(fmt.Sprint(5 * (1 + g.r.IntN(3))))}
	case 1:
		root := g.pick("/src/api", "/src/web")
		return events.RepoStream(model.RepoIDForRoot(root)), events.RepoDiscoveredV1{Root: root, Name: filepath.Base(root),
			RemoteURL: g.pick("", "https://example.com/r.git"), UserEmail: "me@example.com"}
	case 2:
		return events.RepoStream(model.RepoIDForRoot(g.pick("/src/api", "/src/web"))), events.RepoUpdatedV1{Ignored: g.maybe()}
	default:
		return events.SystemStream, events.SystemDaemonStartedV1{Version: "1"}
	}
}

func (g *gen) draft(t *testing.T) events.Draft {
	var stream string
	var data any
	switch g.r.IntN(6) {
	case 0:
		stream, data = g.hook()
	case 1:
		switch g.r.IntN(3) {
		case 0:
			stream, data = g.hook()
		case 1:
			stream, data = g.transcript()
		default:
			stream, data = g.codex()
		}
	case 2:
		stream, data = g.entry()
	case 3:
		stream, data = g.day()
	case 4:
		stream, data = g.catalog()
	default:
		if g.maybe() {
			stream, data = g.rule()
		} else {
			stream, data = g.other()
		}
	}
	d, err := events.NewDraft(stream, data, events.Meta{OccurredAt: g.at(), Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	switch g.r.IntN(25) {
	case 0: // written by a newer binary: unknown version of a handled type
		d.TypeVersion = 7
	case 1: // unknown type on a projected stream
		d.Type = "entry.teleported"
	case 2: // known type, undecodable payload
		d.Data = json.RawMessage(`{"start": 12, "gap_id": [], "ignored": "yes", "key": 3}`)
	}
	return d
}

// dumpAll returns every row of every builtin projection table, sorted.
func dumpAll(t *testing.T, q *sql.DB) map[string][][]string {
	t.Helper()
	out := map[string][][]string{}
	for _, p := range Projectors() {
		for _, tbl := range p.Tables() {
			rows, err := q.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %q", tbl))
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := rows.Columns()
			var all [][]string
			for rows.Next() {
				vals := make([]sql.NullString, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatal(err)
				}
				row := make([]string, len(cols))
				for i, v := range vals {
					row[i] = "NULL"
					if v.Valid {
						row[i] = "'" + v.String
					}
				}
				all = append(all, row)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			slices.SortFunc(all, slices.Compare)
			out[tbl] = all
		}
	}
	return out
}

// DoD (PLAN.md §15.3 row B, §16): replay equals incremental, over random
// event sequences. Incremental = projectors applied inside each append
// transaction (random batch sizes). Replay = `tally rebuild` (reset and
// replay in one transaction) and, separately, a cold start without
// checkpoints (the schema-change path).
func TestReplayEqualsIncremental(t *testing.T) {
	seeds := 40
	if testing.Short() {
		seeds = 8
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			g := &gen{r: rand.New(rand.NewPCG(uint64(seed), 7)), base: time.Date(2026, 11, 2, 14, 0, 0, 0, time.UTC)}
			reg, err := Registry()
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "tally.db")
			d, err := store.Open(ctx, path, store.Options{Projections: reg, UnsafeFastTestIO: true})
			if err != nil {
				t.Fatal(err)
			}
			for n := 0; n < 200; {
				batch := make([]events.Draft, 1+g.r.IntN(4))
				for i := range batch {
					batch[i] = g.draft(t)
				}
				if _, err := d.Append(ctx, batch); err != nil {
					t.Fatal(err)
				}
				n += len(batch)
			}
			incremental := dumpAll(t, d.ReadDB())
			if len(incremental["turns"])+len(incremental["entries"])+len(incremental["days"]) == 0 {
				t.Fatal("generator produced nothing to project")
			}
			if _, err := d.Rebuild(ctx); err != nil {
				t.Fatal(err)
			}
			if rebuilt := dumpAll(t, d.ReadDB()); !reflect.DeepEqual(incremental, rebuilt) {
				t.Fatalf("rebuild differs from incremental\n%s", diff(incremental, rebuilt))
			}
			// Cold start: forget the checkpoints; Open rebuilds everything.
			_ = d.Close()
			raw, err := sql.Open("sqlite", store.DSN(path))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.ExecContext(ctx, "DELETE FROM projection_checkpoints"); err != nil {
				t.Fatal(err)
			}
			_ = raw.Close()
			reg, _ = Registry()
			d, err = store.Open(ctx, path, store.Options{Projections: reg, UnsafeFastTestIO: true})
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if rep := d.ProjectionSync(); len(rep.Rebuilt) != len(Projectors()) {
				t.Fatalf("cold start rebuilt %v", rep.Rebuilt)
			}
			if cold := dumpAll(t, d.ReadDB()); !reflect.DeepEqual(incremental, cold) {
				t.Fatalf("cold replay differs from incremental\n%s", diff(incremental, cold))
			}
		})
	}
}

func diff(a, b map[string][][]string) string {
	s := ""
	for k := range a {
		if !reflect.DeepEqual(a[k], b[k]) {
			s += fmt.Sprintf("table %s:\n incremental %v\n replay      %v\n", k, a[k], b[k])
		}
	}
	return s
}

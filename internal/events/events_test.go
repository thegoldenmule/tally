package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// entryCreatedV2 is a hypothetical v2 used only to exercise the upcaster
// mechanism: it renames description to notes and adds duration_seconds.
type entryCreatedV2 struct {
	Date            model.LocalDate   `json:"date"`
	Start           time.Time         `json:"start"`
	End             time.Time         `json:"end"`
	ProjectID       string            `json:"project_id,omitempty"`
	Notes           string            `json:"notes"`
	Billable        bool              `json:"billable"`
	Origin          model.EntryOrigin `json:"origin"`
	DurationSeconds int64             `json:"duration_seconds"`
}

// TestUpcasterReplaysV1Fixture replays stored v1 envelopes through a v1→v2
// upcaster, as a real v2 would (PLAN.md §5.2 versioning).
func TestUpcasterReplaysV1Fixture(t *testing.T) {
	r := NewRegistry()
	RegisterIn[EntryCreatedV1](r, TypeEntryCreated, 1)
	RegisterIn[entryCreatedV2](r, TypeEntryCreated, 2)
	RegisterUpcaster(r, TypeEntryCreated, 1, func(v EntryCreatedV1) (entryCreatedV2, error) {
		return entryCreatedV2{
			Date: v.Date, Start: v.Start, End: v.End, ProjectID: v.ProjectID,
			Notes: v.Description, Billable: v.Billable, Origin: v.Origin,
			DurationSeconds: int64(v.End.Sub(v.Start) / time.Second),
		}, nil
	})

	raw, err := os.ReadFile(filepath.Join("testdata", "entry.created.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var envs []Envelope
	if err := json.Unmarshal(raw, &envs); err != nil {
		t.Fatal(err)
	}
	want := []entryCreatedV2{
		{Date: model.MustParseLocalDate("2026-11-02"), Start: utc("2026-11-02T15:00:00Z"), End: utc("2026-11-02T16:15:00Z"),
			ProjectID: "01M6H0V0000000000000000PRJ", Notes: "acme-api · ABC-123 — fix pagination", Billable: true,
			Origin: model.OriginProposal, DurationSeconds: 4500},
		{Date: model.MustParseLocalDate("2026-11-02"), Start: utc("2026-11-02T17:00:00Z"), End: utc("2026-11-02T17:30:00Z"),
			Origin: model.OriginUser, DurationSeconds: 1800},
	}
	for i, env := range envs {
		got, err := DecodeAs[entryCreatedV2](r, env)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("event %d:\n got %+v\nwant %+v", i, got, want[i])
		}
	}
	// The same fixture decodes as v1 with the production registry (no upcaster).
	v1, err := DecodeAs[EntryCreatedV1](Default, envs[0])
	if err != nil || v1.ProposalSnapshot == nil || v1.ProposalSnapshot.Evidence[0].Seconds != 4500 {
		t.Fatalf("v1 decode: %+v %v", v1, err)
	}
	// A v2 envelope is unknown to the v1-only production registry.
	envs[0].TypeVersion = 2
	if _, _, err := Decode(envs[0]); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("want ErrUnknownVersion, got %v", err)
	}
}

func TestMissingUpcasterIsAnError(t *testing.T) {
	r := NewRegistry()
	RegisterIn[EntryCreatedV1](r, TypeEntryCreated, 1)
	RegisterIn[entryCreatedV2](r, TypeEntryCreated, 2)
	env := Envelope{ID: "x", Type: TypeEntryCreated, TypeVersion: 1, Data: json.RawMessage(`{}`)}
	if _, _, err := r.Decode(env); err == nil || !strings.Contains(err.Error(), "no upcaster") {
		t.Fatalf("got %v", err)
	}
}

// TestCatalogComplete checks that every event type of PLAN.md §5.3 is registered at v1
// (the *.unarchived types are from CCR MCP-2, codex.rollout_seen from CCR CODEX-1).
func TestCatalogComplete(t *testing.T) {
	want := []string{
		"claude.hook", "claude.transcript_seen", "codex.rollout_seen", "repo.discovered", "repo.worktree_linked", "repo.worktree_unlinked", "git.commit_seen",
		"calendar.source_added", "calendar.source_updated", "calendar.source_removed",
		"calendar.event_upserted", "calendar.event_removed", "system.suspended",
		"entry.created", "entry.updated", "entry.split", "entry.merged", "entry.deleted",
		"gap.marked", "gap.unmarked", "day.approved", "day.reopened", "export.completed",
		"client.created", "client.updated", "client.archived",
		"project.created", "project.updated", "project.archived",
		"task.created", "task.updated", "task.archived",
		"client.unarchived", "project.unarchived", "task.unarchived",
		"rule.created", "rule.updated", "rule.deleted", "settings.changed",
		"undo.applied", "redo.applied",
		"entry.restored", "repo.updated", "proposal.dismissed", "proposal.undismissed",
		"conflict.ignored", "conflict.unignored",
		"system.daemon_started", "system.updated", "system.migrated", "system.backup_created",
		"integration.claude_plugin_rendered", "integration.claude_plugin_installed",
		"integration.claude_plugin_uninstalled", "integration.claude_status_changed",
	}
	var got []string
	for _, s := range Default.Specs() {
		got = append(got, s.Type)
		if s.Version != 1 {
			t.Errorf("%s registered at v%d", s.Type, s.Version)
		}
		if s.Doc == "" || s.Stream == "" || s.Category == "" {
			t.Errorf("%s lacks doc, stream or category", s.Type)
		}
		// Every payload is a JSON object that tolerates missing fields.
		if err := json.Unmarshal([]byte(`{}`), reflect.New(s.GoType).Interface()); err != nil {
			t.Errorf("%s: decode {}: %v", s.Type, err)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("catalog mismatch\n got %v\nwant %v", got, want)
	}
}

func TestDraftRoundTrip(t *testing.T) {
	in := GapMarkedV1{GapID: "01M6H0V000000000000000GAP1", Start: utc("2026-11-02T18:00:00Z"), End: utc("2026-11-02T18:30:00Z"), Kind: model.GapBreak}
	d, err := NewDraft(DayStream(model.MustParseLocalDate("2026-11-02")), in, Meta{Source: SourceUser, Actor: ActorUser, ExpectedVersion: ExpectAny})
	if err != nil {
		t.Fatal(err)
	}
	if d.Type != TypeGapMarked || d.TypeVersion != 1 || d.Stream != "day:2026-11-02" {
		t.Fatalf("draft %+v", d)
	}
	out, err := DecodeAs[GapMarkedV1](Default, Envelope{Type: d.Type, TypeVersion: d.TypeVersion, Data: d.Data})
	if err != nil || out != in {
		t.Fatalf("round trip %+v %v", out, err)
	}
	if _, err := NewDraft("x", struct{ A int }{}, Meta{}); !errors.Is(err, ErrNotRegistered) {
		t.Fatalf("unregistered type: %v", err)
	}
	if _, _, err := Decode(Envelope{Type: "nope.never", TypeVersion: 1}); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("unknown type: %v", err)
	}
}

func TestRegisterPanicsOnDuplicates(t *testing.T) {
	r := NewRegistry()
	RegisterIn[GapUnmarkedV1](r, "a", 1)
	mustPanic(t, func() { RegisterIn[GapMarkedV1](r, "a", 1) })
	mustPanic(t, func() { RegisterIn[GapUnmarkedV1](r, "b", 1) })
	mustPanic(t, func() { RegisterIn[int](r, "c", 1) })
	mustPanic(t, func() {
		RegisterUpcaster(r, "a", 1, func(GapUnmarkedV1) (GapMarkedV1, error) { return GapMarkedV1{}, nil })
	})
}

// TestClaudeHookFieldsMatchC0 checks that every payload key the claude.hook
// normalizer reads appears in at least one real Claude Code payload (C0).
func TestClaudeHookFieldsMatchC0(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "hooks", "*.json"))
	if len(files) == 0 {
		t.Fatal("no C0 fixtures")
	}
	seen := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		for k, v := range m {
			seen[k] = true
			if k == "tool_input" || k == "effort" {
				var sub map[string]json.RawMessage
				_ = json.Unmarshal(v, &sub)
				for sk := range sub {
					seen[k+"."+sk] = true
				}
			}
		}
	}
	// Every ClaudeHookV1 field whose doc says "payload.<key>" must exist in C0.
	ty := reflect.TypeFor[ClaudeHookV1]()
	for i := 0; i < ty.NumField(); i++ {
		doc := ty.Field(i).Tag.Get("doc")
		if key, ok := strings.CutPrefix(doc, "payload."); ok {
			if i := strings.IndexAny(key, " ;:"); i >= 0 {
				key = key[:i]
			}
			if !seen[key] {
				t.Errorf("%s reads payload.%s, which no C0 fixture contains", ty.Field(i).Name, key)
			}
		}
	}
	for _, k := range []string{"source", "reason", "notification_type", "old_cwd", "new_cwd", "trigger", "error", "tool_input.file_path", "tool_input.path"} {
		if !seen[k] {
			t.Errorf("C0 fixtures lack %s", k)
		}
	}
}

func TestDocsListEveryType(t *testing.T) {
	var md, js bytes.Buffer
	if err := Default.WriteDocs(&md, "md"); err != nil {
		t.Fatal(err)
	}
	if err := Default.WriteDocs(&js, "json"); err != nil {
		t.Fatal(err)
	}
	var docs []TypeDoc
	if err := json.Unmarshal(js.Bytes(), &docs); err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if !strings.Contains(md.String(), "`"+d.Type+"` v1") {
			t.Errorf("markdown lacks %s", d.Type)
		}
		if d.Type == TypeEntryCreated && !slices.ContainsFunc(d.Fields, func(f FieldDoc) bool { return f.Name == "proposal_snapshot.confidence" }) {
			t.Errorf("nested fields not documented: %+v", d.Fields)
		}
		if d.Type == TypeGitCommitSeen && !slices.ContainsFunc(d.Fields, func(f FieldDoc) bool { return f.Name == "sha" }) {
			t.Errorf("embedded fields not flattened: %+v", d.Fields)
		}
	}
	if err := Default.WriteDocs(&md, "xml"); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func mustPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	f()
}

func utc(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v.UTC()
}

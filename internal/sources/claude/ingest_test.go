package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/builtin"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/projections/turns"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

var _ app.Service = (*Ingester)(nil)

var ctx = context.Background()

const daysDir = "../../../testdata/fixtures/days"

// fixtureGit is what the day fixtures' README says repo.discovered carries.
func fixtureGit(_ context.Context, root string) GitInfo {
	return GitInfo{RemoteURL: "https://example.com/acme/" + path.Base(filepath.ToSlash(root)) + ".git", UserEmail: "me@example.com"}
}

func openStore(t *testing.T) *store.DB {
	t.Helper()
	return openStoreWith(t, nil)
}

// openStoreWith opens a test store (fast, non-durable I/O) whose commits
// are reported to onAppend.
func openStoreWith(t *testing.T, onAppend func([]events.Envelope)) *store.DB {
	t.Helper()
	reg, err := builtin.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, OnAppend: onAppend, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// stage copies a scenario's spool records into a fresh spool/incoming as
// <id>.json, like the hook would, and returns the spool dir and the names.
func stage(t *testing.T, scenario string) (string, []string) {
	t.Helper()
	sp := filepath.Join(t.TempDir(), "spool")
	in := filepath.Join(sp, spool.IncomingDir)
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(daysDir, scenario, "spool", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no spool records for %s: %v", scenario, err)
	}
	var names []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := spool.Parse(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		n := spool.Filename(rec.ID)
		if err := os.WriteFile(filepath.Join(in, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	return sp, names
}

func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// claudeByDefault sets "agent": "claude" on each decoded turn or interaction
// that has none. The day fixtures leave the agent out, which means claude
// (model.Agent.OrClaude); the projections store and return it explicitly.
func claudeByDefault(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := make([]any, len(list))
	for i, x := range list {
		m, ok := x.(map[string]any)
		if !ok {
			out[i] = x
			continue
		}
		c := make(map[string]any, len(m)+1)
		for k, v := range m {
			c[k] = v
		}
		if _, ok := c["agent"]; !ok {
			c["agent"] = string(model.AgentClaude)
		}
		out[i] = c
	}
	return out
}

// sortByRoot returns a copy of a decoded repo list ordered by "root".
func sortByRoot(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := append([]any(nil), list...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, _ := out[i].(map[string]any)["root"].(string)
		rj, _ := out[j].(map[string]any)["root"].(string)
		return ri < rj
	})
	return out
}

func scenarios(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(daysDir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		// Scenarios with Codex lines (codex/*.json) have inputs the spool
		// alone does not give; internal/app/daymodel and compose check them
		// through every projector.
		if codex, _ := filepath.Glob(filepath.Join(daysDir, e.Name(), "codex", "*.json")); len(codex) > 0 {
			continue
		}
		out = append(out, e.Name())
	}
	if len(out) < 3 {
		t.Fatalf("expected the C5 day scenarios, found %v", out)
	}
	return out
}

// DoD (PLAN.md §15.3 row B): ingesting each day scenario's spool records
// yields exactly that scenario's inputs.json turns, interactions and repos.
func TestIngestDayScenarios(t *testing.T) {
	for _, name := range scenarios(t) {
		t.Run(name, func(t *testing.T) {
			d := openStore(t)
			sp, names := stage(t, name)
			ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit, BatchSize: 7})
			st, err := ing.IngestOnce(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if st.Ingested != len(names) || st.Duplicates+st.Failed+st.Quarantined != 0 {
				t.Fatalf("stats %+v for %d files", st, len(names))
			}
			if left, _ := ing.reader.Pending(); len(left) != 0 {
				t.Fatalf("files left: %v", left)
			}
			raw, err := os.ReadFile(filepath.Join(daysDir, name, "inputs.json"))
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			from, to := time.Time{}.Add(time.Hour), time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
			sc, err := scenario.Load(filepath.Join(daysDir, name))
			if err != nil {
				t.Fatal(err)
			}
			gotTurns, err := turns.ForDay(ctx, d.ReadDB(), from, to, sc.Settings)
			if err != nil {
				t.Fatal(err)
			}
			gotInter, err := turns.Interactions(ctx, d.ReadDB(), from, to)
			if err != nil {
				t.Fatal(err)
			}
			gotRepos, err := repos.List(ctx, d.ReadDB())
			if err != nil {
				t.Fatal(err)
			}
			for field, got := range map[string]any{"turns": gotTurns, "interactions": gotInter, "repos": gotRepos} {
				g := normalize(t, got)
				w := want[field]
				if field != "repos" {
					w = claudeByDefault(w)
				}
				if field == "repos" {
					// The engine canonicalizes repo order, so fixtures may list
					// repos in any order; compare them sorted by root.
					g, w = sortByRoot(g), sortByRoot(w)
				}
				if !reflect.DeepEqual(g, w) {
					gb, _ := json.MarshalIndent(g, "", " ")
					wb, _ := json.MarshalIndent(w, "", " ")
					t.Errorf("%s differ\n got: %s\nwant: %s", field, gb, wb)
				}
			}
		})
	}
}

// Every text field becomes its own blob with created_at = received_at, and
// the event carries only blob ids.
func TestIngestBlobs(t *testing.T) {
	d := openStore(t)
	sp, _ := stage(t, "single-repo")
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit})
	if _, err := ing.IngestOnce(ctx); err != nil {
		t.Fatal(err)
	}
	envs, err := d.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	prompts := 0
	for _, env := range envs {
		if env.Type != events.TypeClaudeHook {
			continue
		}
		h, err := events.DecodeAs[events.ClaudeHookV1](events.Default, env)
		if err != nil {
			t.Fatal(err)
		}
		if h.RawBlob == "" {
			t.Fatalf("%s has no raw blob", env.ID)
		}
		if strings.Contains(string(env.Data), "healthz") {
			t.Fatalf("free text in event data: %s", env.Data)
		}
		if h.HookEvent == "UserPromptSubmit" {
			prompts++
			b, err := d.GetBlob(ctx, h.PromptBlob)
			if err != nil || b.Kind != store.BlobPrompt || !b.CreatedAt.Equal(env.OccurredAt) || len(b.Bytes) == 0 {
				t.Fatalf("prompt blob %+v %v", b, err)
			}
		}
	}
	if prompts == 0 {
		t.Fatal("no prompts ingested")
	}
}

// DoD: a crash between commit and delete leaves the files; the next pass
// dedupes them by id (no new events, no new blobs) and deletes them.
func TestCrashBetweenCommitAndDelete(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "two-parallel-repos")
	crashing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit})
	crashing.opts.remove = func(string) error { return errors.New("killed before delete") }
	st, err := crashing.IngestOnce(ctx)
	if err != nil || st.Ingested != len(names) {
		t.Fatalf("first pass %+v %v", st, err)
	}
	seq, _ := d.MaxSeq(ctx)
	blobs, _ := db.New(d.ReadDB()).CountBlobs(ctx)
	if left, _ := crashing.reader.Pending(); len(left) != len(names) {
		t.Fatalf("files should remain after the simulated crash: %d", len(left))
	}

	// A fresh ingester (the restarted daemon) re-reads every file.
	again := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit})
	st, err = again.IngestOnce(ctx)
	if err != nil || st.Ingested != 0 || st.Duplicates != len(names) || st.Repos != 0 {
		t.Fatalf("re-ingest %+v %v", st, err)
	}
	if n, _ := d.MaxSeq(ctx); n != seq {
		t.Fatalf("re-ingest appended events: %d -> %d", seq, n)
	}
	if n, _ := db.New(d.ReadDB()).CountBlobs(ctx); n != blobs {
		t.Fatalf("re-ingest stored blobs: %d -> %d", blobs, n)
	}
	if left, _ := again.reader.Pending(); len(left) != 0 {
		t.Fatalf("files left after re-ingest: %v", left)
	}
}

func TestQuarantine(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	in := filepath.Join(sp, spool.IncomingDir)
	bad := map[string]string{
		"01M6ECCFRWC438XWKXBTKY2700.json": `{"spool_v": 1, "id": "nope"`,
		"01M6ECCFRWC438XWKXBTKY2701.json": `{"spool_v": 99, "id": "01M6ECCFRWC438XWKXBTKY2701"}`,
	}
	for n, c := range bad {
		if err := os.WriteFile(filepath.Join(in, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(in, "notes.txt"), []byte("ignored"), 0o600)
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit})
	st, err := ing.IngestOnce(ctx)
	if err != nil || st.Quarantined != 2 || st.Ingested != len(names) {
		t.Fatalf("stats %+v %v", st, err)
	}
	if n, _ := ing.QuarantineCount(); n != 2 {
		t.Fatalf("quarantine count %d", n)
	}
	for n := range bad {
		if _, err := os.Stat(filepath.Join(sp, spool.QuarantineDir, n+".error.txt")); err != nil {
			t.Errorf("no reason file for %s: %v", n, err)
		}
	}
	if tot := ing.Totals(); tot.Quarantined != 2 {
		t.Fatalf("totals %+v", tot)
	}
}

// repo.discovered is emitted once per repo, even across passes and restarts.
func TestRepoDiscoveredOnce(t *testing.T) {
	d := openStore(t)
	sp, _ := stage(t, "two-parallel-repos")
	var calls atomic.Int32
	git := func(_ context.Context, root string) GitInfo {
		calls.Add(1)
		return GitInfo{MainRoot: root}
	}
	if st, err := New(Options{Store: d, Spool: sp, GitInfo: git, BatchSize: 3}).IngestOnce(ctx); err != nil || st.Repos != 2 {
		t.Fatalf("first %+v %v", st, err)
	}
	catalog, err := repos.List(ctx, d.ReadDB())
	if err != nil || len(catalog) != 2 {
		t.Fatalf("repos %+v, err %v", catalog, err)
	}
	for _, repo := range catalog {
		if repo.MainRoot != repo.Root {
			t.Errorf("main root %q for repo %q", repo.MainRoot, repo.Root)
		}
	}
	sp2, _ := stage(t, "two-parallel-repos")
	// Different spool, same repos, new ingester: the store already has them.
	files, _ := filepath.Glob(filepath.Join(sp2, spool.IncomingDir, "*.json"))
	for i, f := range files { // give the records new ids so they are new events
		b, _ := os.ReadFile(f)
		var rec map[string]any
		_ = json.Unmarshal(b, &rec)
		id := rec["id"].(string)
		nid := id[:len(id)-2] + string("ABCDEFGHJKMNPQRSTVWXYZ"[i%22]) + "Z"
		rec["id"] = nid
		nb, _ := json.Marshal(rec)
		_ = os.Remove(f)
		_ = os.WriteFile(filepath.Join(filepath.Dir(f), nid+".json"), nb, 0o600)
	}
	st, err := New(Options{Store: d, Spool: sp2, GitInfo: git}).IngestOnce(ctx)
	if err != nil || st.Repos != 0 || st.Ingested != len(files) {
		t.Fatalf("second %+v %v", st, err)
	}
	var n int
	_ = d.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE type = 'repo.discovered'`).Scan(&n)
	if n != 2 {
		t.Fatalf("repo.discovered events: %d", n)
	}
}

// prompt_retention_days = 0: free text is not stored at all.
func TestStoreTextOff(t *testing.T) {
	d := openStore(t)
	sp, _ := stage(t, "single-repo")
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit, StoreText: func(context.Context) bool { return false }})
	if _, err := ing.IngestOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var text int
	_ = d.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM blobs WHERE kind != 'hook_payload'`).Scan(&text)
	if text != 0 {
		t.Fatalf("%d text blobs stored", text)
	}
}

// The ingester also works on the in-memory fake (Tx.DB() is nil there).
func TestIngestWithMemoryStore(t *testing.T) {
	m := storetest.NewMemory()
	sp, names := stage(t, "meeting-overlap")
	ing := New(Options{Store: m, Spool: sp, GitInfo: fixtureGit})
	st, err := ing.IngestOnce(ctx)
	if err != nil || st.Ingested != len(names) || st.Repos != 1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	st, err = New(Options{Store: m, Spool: sp, GitInfo: fixtureGit}).IngestOnce(ctx)
	if err != nil || st.Ingested+st.Repos != 0 {
		t.Fatalf("second pass %+v %v", st, err)
	}
}

// The service picks up files dropped while it runs (fsnotify, or the poll).
func TestServiceWatchesIncoming(t *testing.T) {
	hooks := make(chan int, 64)
	d := openStoreWith(t, func(envs []events.Envelope) {
		k := 0
		for _, e := range envs {
			if e.Type == events.TypeClaudeHook {
				k++
			}
		}
		hooks <- k
	})
	sp := filepath.Join(t.TempDir(), "spool")
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit, PollInterval: 500 * time.Millisecond})
	if err := ing.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ing.Stop(ctx) }()
	if err := ing.Start(ctx); err == nil {
		t.Fatal("second Start succeeded")
	}
	src, names := stage(t, "single-repo")
	for _, n := range names {
		// tmp-then-rename, like the hook.
		b, _ := os.ReadFile(filepath.Join(src, spool.IncomingDir, n))
		tmp := filepath.Join(sp, spool.TmpDir)
		_ = os.MkdirAll(tmp, 0o700)
		if err := os.WriteFile(filepath.Join(tmp, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(tmp, n), filepath.Join(sp, spool.IncomingDir, n)); err != nil {
			t.Fatal(err)
		}
	}
	timeout := time.After(10 * time.Second)
	for n := 0; n < len(names); {
		select {
		case k := <-hooks:
			n += k
		case <-timeout:
			t.Fatalf("ingested %d of %d", n, len(names))
		}
	}
	if err := ing.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ing.Stop(ctx); err != nil {
		t.Fatal("second Stop failed")
	}
}

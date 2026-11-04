package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

// hookAt appends a SessionStart reporting transcript path p at time at.
func hookAt(t *testing.T, d *store.DB, session, p string, at time.Time) {
	t.Helper()
	h := events.ClaudeHookV1{HookEvent: "SessionStart", SessionID: session, TranscriptPath: p, Cwd: "/src/x", ReceivedAt: at}
	dr, err := events.NewDraft(events.SessionStream(session), h, events.Meta{Source: events.SourceHook, OccurredAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(context.Background(), []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
}

// TestBackfillRootRules (review of L5, PLAN.md §7.2): besides the daemon's
// own projects dir, a learned root is accepted when it is named
// "projects" and not shallow (a session whose shell set another
// CLAUDE_CONFIG_DIR), or when a hook record reported its config dir;
// shallow roots, home and its ancestors stay refused.
func TestBackfillRootRules(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	tmp := t.TempDir()
	home := filepath.Join(tmp, "projects", "me") // its ancestor <tmp>/projects is not a root
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	now := time.Now()
	daemonRoot := filepath.Join(tmp, "daemon", "projects")
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), Now: func() time.Time { return now },
		AllowedRoots: func() []string { return []string{daemonRoot} }})

	shellCfg := filepath.Join(tmp, "dot-config", "claude", "projects")
	vol := filepath.VolumeName(tmp) + string(filepath.Separator)
	shallow := filepath.Join(vol, "projects")
	homeAncestor := filepath.Join(tmp, "projects")
	hookAt(t, d, "s1", filepath.Join(shellCfg, "-src-x", "s1.jsonl"), now)
	hookAt(t, d, "s2", filepath.Join(shallow, "-src-x", "s2.jsonl"), now)
	hookAt(t, d, "s3", filepath.Join(homeAncestor, "-src-x", "s3.jsonl"), now)
	hookAt(t, d, "s4", filepath.Join(daemonRoot, "-src-x", "s4.jsonl"), now)
	roots, ignored, err := b.roots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(roots, dedupeRoots([]string{daemonRoot, shellCfg})) {
		t.Fatalf("roots %v", roots)
	}
	if !slices.Equal(ignored, dedupeRoots([]string{shallow, homeAncestor})) {
		t.Fatalf("ignored %v", ignored)
	}
	// A hook record's CLAUDE_CONFIG_DIR makes that projects dir a root.
	b.AllowConfigDir(tmp)
	b.AllowConfigDir("relative/dir")
	roots, ignored, _ = b.roots(ctx)
	if !slices.Contains(roots, homeAncestor) || slices.Contains(ignored, homeAncestor) {
		t.Fatalf("after AllowConfigDir: roots %v ignored %v", roots, ignored)
	}
}

// TestBackfillIgnoredRootsWindow: an ignored root is reported (and logged)
// once while its sessions are recent, and stops being reported after 30
// days, so the doctor warning clears.
func TestBackfillIgnoredRootsWindow(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	now := time.Now()
	var logs bytes.Buffer
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), Now: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), AllowedRoots: func() []string { return nil }})
	outside := filepath.Join(t.TempDir(), "etc")
	hookAt(t, d, "s1", filepath.Join(outside, "x", "s1.jsonl"), now.Add(-time.Hour))
	for range 3 {
		st, err := b.Pass(ctx)
		if err != nil || !slices.Equal(st.IgnoredRoots, []string{outside}) {
			t.Fatalf("pass %+v, %v", st, err)
		}
	}
	if n := strings.Count(logs.String(), "ignoring transcript roots"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, logs.String())
	}
	now = now.Add(31 * 24 * time.Hour)
	if st, _ := b.Pass(ctx); len(st.IgnoredRoots) != 0 {
		t.Fatalf("stale root still reported: %+v", st)
	}
}

// TestDefaultGitInfoNonLocal (review of L7): a relative or UNC root is
// never read and git never runs there.
func TestDefaultGitInfoNonLocal(t *testing.T) {
	for _, root := range []string{"rel/repo", `\\server\share\repo`, "//server/share/repo"} {
		if r, e := DefaultGitInfo(context.Background(), root); r != "" || e != "" {
			t.Errorf("DefaultGitInfo(%q) = %q, %q", root, r, e)
		}
	}
}

// TestIngestReportsConfigDir: the ingester hands each record's
// CLAUDE_CONFIG_DIR to OnConfigDir (wired to Backfill.AllowConfigDir).
func TestIngestReportsConfigDir(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	p := filepath.Join(sp, spool.IncomingDir, names[0])
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := spool.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "claude-cfg")
	rec.Env["CLAUDE_CONFIG_DIR"] = cfg
	out, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out, 0o600); err != nil {
		t.Fatal(err)
	}
	var got []string
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit, OnConfigDir: func(dir string) { got = append(got, dir) }})
	if _, err := ing.IngestOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{cfg}) {
		t.Fatalf("OnConfigDir got %v", got)
	}
}

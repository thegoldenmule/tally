package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

// run executes the root command with args and returns its stdout. Flag
// values are reset first, since cobra keeps them in package variables.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var reset func(c *cobra.Command)
	reset = func(c *cobra.Command) {
		for _, fs := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				if sv, ok := f.Value.(pflag.SliceValue); ok {
					_ = sv.Replace(nil)
				} else {
					_ = f.Value.Set(f.DefValue)
				}
				f.Changed = false
			})
		}
		for _, s := range c.Commands() {
			reset(s)
		}
	}
	reset(rootCmd)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), err
}

// seed creates <dir>/tally.db with a few events and blobs.
func seed(t *testing.T) (string, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	p := runtime.NewPaths(dir, "")
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(context.Background(), p.DB, store.Options{Projections: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	day := model.MustParseLocalDate("2026-11-02")
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	var drafts []events.Draft
	for i, id := range []string{"e1", "e2", "e3"} {
		dr, err := events.NewDraft(events.EntryStream(id), events.EntryCreatedV1{Date: day, Start: at.Add(time.Duration(i) * time.Hour),
			End: at.Add(time.Duration(i+1) * time.Hour), Origin: model.OriginUser}, events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		drafts = append(drafts, dr)
	}
	if _, err := d.Append(context.Background(), drafts); err != nil {
		t.Fatal(err)
	}
	for _, k := range []store.BlobKind{store.BlobPrompt, store.BlobPrompt, store.BlobCommand, store.BlobHookPayload} {
		if _, err := d.PutBlob(context.Background(), k, []byte("x"), at.AddDate(0, -6, 0)); err != nil {
			t.Fatal(err)
		}
	}
	return dir, d
}

func TestExportEvents(t *testing.T) {
	dir, _ := seed(t)
	out, err := run(t, "export-events", "--data-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	n := 0
	for sc.Scan() {
		var env events.Envelope
		if err := json.Unmarshal(sc.Bytes(), &env); err != nil {
			t.Fatalf("line %d: %v", n, err)
		}
		n++
		if env.Seq != int64(n) || env.Type != events.TypeEntryCreated {
			t.Fatalf("line %d: %+v", n, env)
		}
	}
	if n != 3 {
		t.Fatalf("%d lines", n)
	}
	file := filepath.Join(t.TempDir(), "events.jsonl")
	if _, err := run(t, "export-events", "--data-dir", dir, "-o", file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != out {
		t.Fatal("file output differs from stdout")
	}
	if _, err := run(t, "export-events", "--data-dir", dir, "--format", "csv"); err == nil {
		t.Fatal("csv accepted")
	}
	if _, err := run(t, "export-events", "--data-dir", t.TempDir()); err == nil {
		t.Fatal("missing database accepted")
	}
}

func TestEventsTail(t *testing.T) {
	dir, _ := seed(t)
	out, err := run(t, "events", "tail", "--data-dir", dir, "-n", "2")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"seq":3`) {
		t.Fatalf("tail: %q", out)
	}
	if out, _ := run(t, "events", "--data-dir", dir); !strings.Contains(out, "tail") {
		t.Fatalf("events help: %q", out)
	}
}

func TestRebuildCommand(t *testing.T) {
	dir, d := seed(t)
	out, err := run(t, "rebuild", "--data-dir", dir, "--projection", "entries", "--projection", "days")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "rebuilt entries, days from 3 events") {
		t.Fatalf("rebuild: %q", out)
	}
	out, err = run(t, "rebuild", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "turns") {
		t.Fatalf("rebuild all: %q %v", out, err)
	}
	var n int
	_ = d.ReadDB().QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&n)
	if n != 3 {
		t.Fatalf("entries after rebuild %d", n)
	}
	if _, err := run(t, "rebuild", "--data-dir", dir, "--projection", "nope"); err == nil {
		t.Fatal("unknown projection accepted")
	}
	if _, err := run(t, "rebuild", "--data-dir", t.TempDir()); err == nil {
		t.Fatal("rebuild created a database")
	}
}

func TestPurgeCommand(t *testing.T) {
	dir, _ := seed(t)
	out, err := run(t, "purge", "--data-dir", dir, "--kind", "prompt", "--before", "2026-11-01")
	if err != nil || !strings.Contains(out, "purged 2 blobs (prompt)") {
		t.Fatalf("purge prompt: %q %v", out, err)
	}
	// text: the command and the redacted hook payload (it holds free text).
	out, err = run(t, "purge", "--data-dir", dir, "--kind", "text", "--before", "2026-11-01T00:00:00Z")
	if err != nil || !strings.HasPrefix(out, "purged 2 blobs") {
		t.Fatalf("purge text: %q %v", out, err)
	}
	for _, args := range [][]string{
		{"purge", "--data-dir", dir, "--kind", "prompt"},
		{"purge", "--data-dir", dir, "--before", "2026-11-01"},
		{"purge", "--data-dir", dir, "--kind", "secrets", "--before", "2026-11-01"},
		{"purge", "--data-dir", dir, "--kind", "prompt", "--before", "yesterday"},
		{"purge", "--data-dir", dir, "--kind", "prompt", "--before", time.Now().AddDate(0, 0, 2).Format("2006-01-02")},
	} {
		if _, err := run(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

// rebuild and purge refuse while the daemon holds daemon.lock.
func TestOfflineWritesRefuseWhileDaemonRuns(t *testing.T) {
	dir, _ := seed(t)
	lock := flock.New(runtime.NewPaths(dir, "").DaemonLock)
	ok, err := lock.TryLock()
	if err != nil || !ok {
		t.Fatalf("take lock: %v %v", ok, err)
	}
	for _, args := range [][]string{
		{"rebuild", "--data-dir", dir},
		{"purge", "--data-dir", dir, "--kind", "text", "--before", "2026-11-01"},
	} {
		if _, err := run(t, args...); !errors.Is(err, ErrDaemonRunning) {
			t.Errorf("%v: want ErrDaemonRunning, got %v", args, err)
		}
	}
	_ = lock.Unlock()
	if _, err := run(t, "rebuild", "--data-dir", dir); err != nil {
		t.Fatalf("after the daemon stopped: %v", err)
	}
	// Read-only commands never need the lock.
	ok, _ = lock.TryLock()
	defer lock.Unlock()
	if !ok {
		t.Fatal("rebuild kept the lock")
	}
	if _, err := run(t, "export-events", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
}

func TestResolveDataDir(t *testing.T) {
	t.Setenv(runtime.EnvDataDir, "/from/env")
	if d, err := resolveDataDir("/from/flag"); err != nil || d != "/from/flag" {
		t.Fatalf("flag: %q %v", d, err)
	}
	if d, err := resolveDataDir(""); err != nil || d != "/from/env" {
		t.Fatalf("env: %q %v", d, err)
	}
}

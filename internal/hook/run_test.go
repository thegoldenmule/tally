package hook

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
)

func noGit(string) *spool.Git { return nil }

func stopPayload(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtureDir, "Stop.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTallyChildGuard(t *testing.T) {
	data := t.TempDir()
	res, err := Run(Options{
		DataDir: data, Stdin: bytes.NewReader(stopPayload(t)), FindGit: noGit,
		LookupEnv: envFrom(map[string]string{runtime.EnvChild: "1"}),
	})
	if err != nil || !res.Skipped {
		t.Fatalf("res %+v err %v", res, err)
	}
	if entries, _ := os.ReadDir(data); len(entries) != 0 {
		t.Errorf("guarded run touched the data dir: %v", entries)
	}
}

func TestAtomicWrite(t *testing.T) {
	data := t.TempDir()
	for range 3 {
		if _, err := Run(Options{DataDir: data, Stdin: bytes.NewReader(stopPayload(t)), LookupEnv: envFrom(nil), FindGit: noGit}); err != nil {
			t.Fatal(err)
		}
	}
	p := runtime.NewPaths(data, "")
	if tmp, _ := os.ReadDir(p.SpoolTmp); len(tmp) != 0 {
		t.Errorf("spool/tmp not empty: %v", tmp)
	}
	in, _ := os.ReadDir(p.SpoolIncoming)
	if len(in) != 3 {
		t.Fatalf("incoming has %d files", len(in))
	}
	names := []string{}
	for _, e := range in {
		names = append(names, e.Name())
		b, err := os.ReadFile(filepath.Join(p.SpoolIncoming, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := spool.Parse(b); err != nil {
			t.Error(err)
		}
		if goruntime.GOOS != "windows" {
			if fi, _ := e.Info(); fi.Mode().Perm() != spool.FileMode {
				t.Errorf("mode %v", fi.Mode().Perm())
			}
		}
	}
	if u := slices.Compact(slices.Sorted(slices.Values(names))); len(u) != 3 {
		t.Errorf("file names not unique: %v", names)
	}
}

func TestErrorsAreLoggedNotPrinted(t *testing.T) {
	data := t.TempDir()
	_, err := Run(Options{DataDir: data, Stdin: strings.NewReader("not json"), LookupEnv: envFrom(nil), FindGit: noGit})
	if err == nil {
		t.Fatal("expected an error")
	}
	p := runtime.NewPaths(data, "")
	b, rerr := os.ReadFile(p.HookErrorsLog)
	if rerr != nil || !bytes.Contains(b, []byte(`"error":"hook: payload`)) {
		t.Fatalf("hook-errors.log %q %v", b, rerr)
	}
	if in, _ := os.ReadDir(p.SpoolIncoming); len(in) != 0 {
		t.Error("invalid payload produced a record")
	}
}

func TestErrorLogIsCapped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "hook-errors.log")
	line := errorLine{At: time.Now(), Event: "Stop", Error: strings.Repeat("x", 40000)}
	for range (2*MaxErrorLogBytes)/40000 + 4 {
		logError(path, line)
	}
	for _, p := range []string{path, path + ".1"} {
		fi, err := os.Stat(p)
		if err != nil || fi.Size() > MaxErrorLogBytes {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
}

func TestSessionStartEnsuresDaemon(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "SessionStart.startup.print.json"))
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	var got runtime.Paths
	var order []string
	res, err := Run(Options{
		DataDir: data, Stdin: bytes.NewReader(raw), LookupEnv: envFrom(nil), FindGit: noGit,
		EnsureDaemon: func(p runtime.Paths) error {
			got = p
			if in, _ := os.ReadDir(p.SpoolIncoming); len(in) == 1 {
				order = append(order, "record-before-ensure")
			}
			return nil
		},
	})
	if err != nil || !res.EnsuredDaemon || got.DataDir != data || len(order) != 1 {
		t.Fatalf("res %+v err %v paths %+v order %v", res, err, got, order)
	}

	// The stub panics, a broken implementation may hang: neither escapes.
	for name, fn := range map[string]func(runtime.Paths) error{
		"panic": func(runtime.Paths) error { panic("not implemented") },
		"error": func(runtime.Paths) error { return errors.New("spawn failed") },
		"hang":  func(runtime.Paths) error { time.Sleep(time.Hour); return nil },
	} {
		start := time.Now()
		res, err := Run(Options{
			DataDir: t.TempDir(), Stdin: bytes.NewReader(raw), LookupEnv: envFrom(nil), FindGit: noGit,
			EnsureDaemon: fn, EnsureTimeout: 50 * time.Millisecond,
		})
		if err == nil || res.Path == "" || time.Since(start) > time.Second {
			t.Errorf("%s: res %+v err %v after %s", name, res, err, time.Since(start))
		}
	}
}

func TestOtherEventsDoNotEnsureDaemon(t *testing.T) {
	_, err := Run(Options{
		DataDir: t.TempDir(), Stdin: bytes.NewReader(stopPayload(t)), LookupEnv: envFrom(nil), FindGit: noGit,
		EnsureDaemon: func(runtime.Paths) error { t.Error("EnsureDaemon on Stop"); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
}

// bigReader yields a JSON payload larger than the stdin limit and counts
// how much of it was consumed.
type bigReader struct {
	r    io.Reader
	read int
}

func (b *bigReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.read += n
	return n, err
}

func TestStdinCap(t *testing.T) {
	head := `{"session_id":"s","transcript_path":"/t","cwd":"/r","hook_event_name":"PostToolUse","tool_name":"Read","tool_response":{"content":"`
	total := len(head) + spool.MaxStdinBytes + 1000
	br := &bigReader{r: io.MultiReader(strings.NewReader(head), strings.NewReader(strings.Repeat("a", spool.MaxStdinBytes+1000)), strings.NewReader(`"}}`))}
	res, err := Run(Options{DataDir: t.TempDir(), Stdin: br, LookupEnv: envFrom(nil), FindGit: noGit})
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("want a truncation note, got %v", err)
	}
	if br.read != total+3 {
		t.Errorf("stdin not drained: read %d of %d", br.read, total+3)
	}
	if res.Path == "" {
		t.Fatal("no record for an oversized payload")
	}
	b, _ := os.ReadFile(res.Path)
	r, perr := spool.Parse(b)
	if perr != nil {
		t.Fatal(perr)
	}
	if h, _ := r.Header(); h.HookEventName != "PostToolUse" || !bytes.Contains(r.Payload, []byte(`"_truncated":true`)) {
		t.Errorf("salvaged payload %s", r.Payload)
	}
}

func TestNoDataDir(t *testing.T) {
	payload := stopPayload(t)
	t.Chdir(t.TempDir())
	if _, err := Run(Options{Stdin: bytes.NewReader(payload), LookupEnv: envFrom(nil), FindGit: noGit}); err == nil {
		t.Fatal("expected an error without a data dir")
	}
	if entries, _ := os.ReadDir("."); len(entries) != 0 {
		t.Errorf("wrote relative to the working directory: %v", entries)
	}
	// A relative data dir must not put spool files (prompts) into the cwd.
	for _, rel := range []string{"data", "./tally", filepath.Join("a", "b")} {
		if _, err := Run(Options{DataDir: rel, Stdin: bytes.NewReader(payload), LookupEnv: envFrom(nil), FindGit: noGit}); err == nil {
			t.Errorf("relative data dir %q accepted", rel)
		}
	}
	if entries, _ := os.ReadDir("."); len(entries) != 0 {
		t.Errorf("relative data dir wrote into the working directory: %v", entries)
	}
}

func TestParseArgs(t *testing.T) {
	cases := map[string]Args{
		"--data-dir /d --plugin-version 0.3.0":          {"/d", "0.3.0"},
		"--plugin-version=1.2 --data-dir=/x --future y": {"/x", "1.2"},
		"--unknown --data-dir":                          {},
		"":                                              {},
	}
	for in, want := range cases {
		if got := ParseArgs(strings.Fields(in)); got != want {
			t.Errorf("ParseArgs(%q) = %+v, want %+v", in, got, want)
		}
	}
	// Paths with spaces arrive as one argv element (exec form).
	if got := ParseArgs([]string{"--data-dir", "/Users/me/Library/Application Support/tally"}); got.DataDir != "/Users/me/Library/Application Support/tally" {
		t.Errorf("got %+v", got)
	}
}

package hook

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
)

// buildLDFlags are the link flags of the binary every exec test, the
// cold-start gate and the benchmark run (one build per test process, and
// `task test` and `task bench:hook` share the build cache). There is no
// -trimpath on purpose: it changes build IDs, so the build could not reuse
// the package archives `go test ./...` already compiled, and on Windows CI
// that recompile took most of the package's 40 s.
const buildLDFlags = "-s -w -X main.version=0.0.0-test"

var (
	buildDir string
	buildExe string
	buildErr error
)

// TestMain builds the full tally binary once, before any test runs, unless
// -short is set or TALLY_HOOK_EXE names a prebuilt binary.
func TestMain(m *testing.M) {
	flag.Parse()
	if !testing.Short() && os.Getenv("TALLY_HOOK_EXE") == "" {
		buildExe, buildErr = buildTally()
	}
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func buildTally() (string, error) {
	var err error
	buildDir, err = os.MkdirTemp("", "tally-hook-exec-")
	if err != nil {
		return "", err
	}
	exe := filepath.Join(buildDir, "tally"+exeSuffix())
	out, err := exec.Command("go", "build", "-ldflags", buildLDFlags, "-o", exe, "github.com/thegoldenmule/tally").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build: %v\n%s", err, out)
	}
	return exe, nil
}

// tallyBinary returns the binary built by TestMain. Set TALLY_HOOK_EXE to
// measure a prebuilt binary instead (for example a split tally-hook or a
// release build).
func tallyBinary(tb testing.TB) string {
	tb.Helper()
	if exe := os.Getenv("TALLY_HOOK_EXE"); exe != "" {
		return exe
	}
	if testing.Short() {
		tb.Skip("execs the tally binary")
	}
	if buildErr != nil {
		tb.Fatal(buildErr)
	}
	return buildExe
}

// benchMode reports whether TALLY_HOOK_BENCH=1 (task bench:hook) asked for
// the high exec counts.
func benchMode() bool { return os.Getenv("TALLY_HOOK_BENCH") == "1" }

// execFixtures are the fixtures the exec test runs: one per hook event
// normally (the in-process golden test covers all 46), every fixture in
// bench mode.
func execFixtures(t *testing.T) []string {
	t.Helper()
	all := fixtures(t)
	if benchMode() {
		return all
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range all {
		event, _, _ := strings.Cut(filepath.Base(p), ".")
		if !seen[event] {
			seen[event] = true
			out = append(out, p)
		}
	}
	return out
}

// hookEnv is a minimal environment for the hook child: no inherited CLAUDE_*
// variables, no daemon start, a temp data dir as the fallback.
func hookEnv(data string, extra ...string) []string {
	env := runtime.ChildEnv(os.Environ())
	env = slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, runtime.EnvDataDir+"=") || strings.HasPrefix(kv, "GODEBUG=")
	})
	env = append(env, EnvNoDaemon+"=1", runtime.EnvDataDir+"="+data,
		"CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CODE_SESSION_ATTENDED=1", "CLAUDE_CODE_MESSAGING_TOKEN=0000")
	return append(env, extra...)
}

type execResult struct {
	code           int
	stdout, stderr []byte
	elapsed        time.Duration
}

func runHook(tb testing.TB, exe string, stdin []byte, env []string, args ...string) execResult {
	tb.Helper()
	cmd := exec.Command(exe, append([]string{"hook"}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Env = env
	cmd.Dir = os.TempDir()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	err := cmd.Run()
	r := execResult{stdout: out.Bytes(), stderr: errb.Bytes(), elapsed: time.Since(start)}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		tb.Fatal(err)
	}
	return r
}

// TestBinaryNeverPrints execs the real binary on every C0 fixture and on
// hostile inputs: it must exit 0 with empty stdout and stderr every time.
func TestBinaryNeverPrints(t *testing.T) {
	t.Parallel()
	exe := tallyBinary(t)
	data := t.TempDir()
	args := []string{"--data-dir", data, "--plugin-version", "0.3.0"}
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, path := range execFixtures(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		r := runHook(t, exe, raw, hookEnv(data), args...)
		if r.code != 0 || len(r.stdout) != 0 || len(r.stderr) != 0 {
			t.Errorf("%s: exit %d stdout %q stderr %q", filepath.Base(path), r.code, r.stdout, r.stderr)
		}
		n++
	}
	hostile := map[string]struct {
		stdin []byte
		env   []string
		args  []string
	}{
		"invalid json":   {[]byte("{nope"), nil, args},
		"empty stdin":    {nil, nil, args},
		"unknown flags":  {stopFixture(t), nil, append([]string{"--future-flag", "x", "--help", "-v"}, args...)},
		"no args":        {stopFixture(t), nil, nil},
		"tally child":    {stopFixture(t), []string{runtime.EnvChild + "=1"}, args},
		"bad data dir":   {stopFixture(t), nil, []string{"--data-dir", notADir}},
		"session start":  {readFixture(t, "SessionStart.startup.print.json"), nil, args},
		"version flag":   {stopFixture(t), nil, []string{"--version"}},
		"oversized json": {append(append([]byte(`{"session_id":"s","transcript_path":"/t","cwd":"/r","hook_event_name":"PostToolUse","tool_response":"`), bytes.Repeat([]byte("a"), spool.MaxStdinBytes)...), `"}`...), nil, args},
	}
	for name, h := range hostile {
		r := runHook(t, exe, h.stdin, hookEnv(data, h.env...), h.args...)
		if r.code != 0 || len(r.stdout) != 0 || len(r.stderr) != 0 {
			t.Errorf("%s: exit %d stdout %q stderr %q", name, r.code, r.stdout, r.stderr)
		}
	}
	p := runtime.NewPaths(data, exeSuffix())
	in, _ := os.ReadDir(p.SpoolIncoming)
	// fixtures + unknown flags + no args (TALLY_DATA_DIR) + session start + version flag + oversized
	if want := n + 5; len(in) != want {
		t.Errorf("incoming has %d records, want %d", len(in), want)
	}
	if b, _ := os.ReadFile(p.HookErrorsLog); !bytes.Contains(b, []byte("hook: payload")) {
		t.Errorf("hook-errors.log lacks the invalid-payload error: %q", b)
	}
	for _, e := range in {
		b, _ := os.ReadFile(filepath.Join(p.SpoolIncoming, e.Name()))
		if bytes.Contains(b, []byte("CLAUDE_CODE_MESSAGING_TOKEN")) {
			t.Errorf("%s records the messaging token", e.Name())
		}
	}
}

// TestBinaryRelativeDataDir: a relative --data-dir or TALLY_DATA_DIR must
// write nothing, least of all spool files in the repo Claude runs in.
func TestBinaryRelativeDataDir(t *testing.T) {
	t.Parallel()
	exe := tallyBinary(t)
	cwd := t.TempDir()
	for _, c := range []struct{ args, env []string }{
		{[]string{"--data-dir", "tally-data", "--plugin-version", "0.3.0"}, nil},
		{nil, []string{runtime.EnvDataDir + "=rel/data"}},
	} {
		cmd := exec.Command(exe, append([]string{"hook"}, c.args...)...)
		cmd.Stdin = bytes.NewReader(stopFixture(t))
		cmd.Env = append(hookEnv("unused"), c.env...) // later entries win
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		if err != nil || len(out) != 0 {
			t.Errorf("args %v env %v: err %v output %q", c.args, c.env, err, out)
		}
	}
	if entries, _ := os.ReadDir(cwd); len(entries) != 0 {
		t.Errorf("relative data dir wrote into the cwd: %v", entries)
	}
}

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func stopFixture(t testing.TB) []byte { return readFixture(t, "Stop.json") }

// Budget is the hook's cold-start p95 budget on this OS (PLAN.md §2).
func Budget() time.Duration {
	if goruntime.GOOS == "windows" {
		return 60 * time.Millisecond
	}
	return 30 * time.Millisecond
}

// benchPayloads are the payloads the cold-start gate measures: the hot
// async event, the biggest common payload, and the two sync events.
var benchPayloads = []string{
	"PostToolUse.Bash.json", "PostToolUse.Edit.json", "SessionStart.startup.print.json", "SessionEnd.other.print.json",
}

// TestColdStartBudget is the A4 gate behind `task bench:hook`: it execs the
// built binary as Claude Code would and fails when the p95 wall time of
// `tally hook` exceeds the budget. It also logs package init costs from
// GODEBUG=inittrace=1. Enabled by TALLY_HOOK_BENCH=1 (runs default 200 per
// payload, TALLY_HOOK_BENCH_N overrides).
func TestColdStartBudget(t *testing.T) {
	if !benchMode() {
		t.Skip("set TALLY_HOOK_BENCH=1 (task bench:hook)")
	}
	exe := tallyBinary(t)
	runs := 200
	if v, err := strconv.Atoi(os.Getenv("TALLY_HOOK_BENCH_N")); err == nil && v > 0 {
		runs = v
	}
	data := t.TempDir()
	args := []string{"--data-dir", data, "--plugin-version", "0.3.0"}
	env := hookEnv(data)

	logInitTrace(t, exe, data, args)

	var all []time.Duration
	for _, name := range benchPayloads {
		raw := readFixture(t, name)
		for range 5 { // warm the page cache
			runHook(t, exe, raw, env, args...)
		}
		var ts []time.Duration
		for range runs {
			r := runHook(t, exe, raw, env, args...)
			if r.code != 0 || len(r.stdout)+len(r.stderr) != 0 {
				t.Fatalf("%s: exit %d stdout %q stderr %q", name, r.code, r.stdout, r.stderr)
			}
			ts = append(ts, r.elapsed)
		}
		all = append(all, ts...)
		t.Logf("%-36s %s", name, summary(ts))
	}
	p95 := percentile(all, 95)
	t.Logf("%-36s %s (budget p95 < %s, %s/%s)", "ALL", summary(all), Budget(), goruntime.GOOS, goruntime.GOARCH)
	if p95 >= Budget() {
		t.Fatalf("hook cold start p95 %s is over the %s budget", p95, Budget())
	}
}

// logInitTrace runs the hook once with GODEBUG=inittrace=1 and logs the
// total and the slowest package initializers.
func logInitTrace(t *testing.T, exe, data string, args []string) {
	t.Helper()
	r := runHook(t, exe, stopFixture(t), append(hookEnv(data), "GODEBUG=inittrace=1"), args...)
	type pkg struct {
		name string
		ms   float64
	}
	var pkgs []pkg
	var total float64
	for _, line := range strings.Split(string(r.stderr), "\n") {
		// init <pkg> @<start> ms, <clock> ms clock, <bytes> bytes, <n> allocs
		f := strings.Fields(line)
		if len(f) < 6 || f[0] != "init" {
			continue
		}
		ms, err := strconv.ParseFloat(f[4], 64)
		if err != nil {
			continue
		}
		pkgs = append(pkgs, pkg{f[1], ms})
		total += ms
	}
	slices.SortFunc(pkgs, func(a, b pkg) int {
		switch {
		case a.ms > b.ms:
			return -1
		case a.ms < b.ms:
			return 1
		}
		return 0
	})
	var top []string
	for _, p := range pkgs[:min(6, len(pkgs))] {
		top = append(top, fmt.Sprintf("%s %.3fms", p.name, p.ms))
	}
	t.Logf("inittrace: %d packages, %.2f ms total init clock; slowest: %s", len(pkgs), total, strings.Join(top, ", "))
}

func percentile(ts []time.Duration, p int) time.Duration {
	s := slices.Clone(ts)
	slices.Sort(s)
	i := (len(s)*p + 99) / 100
	return s[max(0, min(len(s)-1, i-1))]
}

func summary(ts []time.Duration) string {
	ms := func(d time.Duration) string { return fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000) }
	return fmt.Sprintf("n=%d p50=%s p95=%s p99=%s max=%s", len(ts), ms(percentile(ts, 50)), ms(percentile(ts, 95)), ms(percentile(ts, 99)), ms(slices.Max(ts)))
}

// BenchmarkHookColdStart execs `tally hook` once per iteration with the
// PostToolUse.Bash fixture (process start, init, redaction, spool write).
func BenchmarkHookColdStart(b *testing.B) {
	exe := tallyBinary(b)
	raw := readFixture(b, "PostToolUse.Bash.json")
	data := b.TempDir()
	env := hookEnv(data)
	args := []string{"--data-dir", data, "--plugin-version", "0.3.0"}
	for b.Loop() {
		if r := runHook(b, exe, raw, env, args...); r.code != 0 {
			b.Fatalf("exit %d", r.code)
		}
	}
}

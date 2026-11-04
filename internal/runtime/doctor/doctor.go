// Package doctor implements `tally doctor` (PLAN.md §10.4): a list of checks,
// each returning ok, warn, fail or skip with a detail and a suggested fix.
//
// WP D ships the runtime checks (data directory, auth token, daemon, lock,
// autostart, installed binary, PATH, spool backlog and quarantine, logs,
// clock and time zone). Other work packages add theirs with [Register] from
// their own packages, or the composition root passes them to [Run]:
// database integrity (B), Claude integration status (A, §11.4), calendar
// sources (F), update source and egress rules (G). Check names are stable
// snake_case ids (`tally doctor --json` is a contract for scripts).
//
// `--bundle` writes a local zip ([WriteBundle]); nothing is ever uploaded.
package doctor

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Status of one check.
type Status string

// Status values.
const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Result is one check's outcome.
type Result struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	// Fix is what the user can do about a warn or fail.
	Fix string `json:"fix,omitempty"`
}

// Check is one diagnostic. Run must not change anything and should finish
// within a few seconds; it receives the environment the CLI resolved.
type Check struct {
	Name string
	Run  func(ctx context.Context, env Env) Result
}

// Report is the doctor's output.
type Report struct {
	GeneratedAt time.Time `json:"generated_at"`
	Version     string    `json:"version"`
	OK          bool      `json:"ok"`
	Results     []Result  `json:"results"`
}

var (
	mu         sync.Mutex
	registered []Check
)

// Register adds a check to every future [Run] that uses [Checks]. It is
// meant for package init or the composition root; names must be unique.
func Register(c Check) {
	mu.Lock()
	defer mu.Unlock()
	for _, x := range registered {
		if x.Name == c.Name {
			panic("doctor: check " + c.Name + " registered twice")
		}
	}
	registered = append(registered, c)
}

// Checks returns the built-in checks followed by the registered ones.
func Checks() []Check {
	mu.Lock()
	defer mu.Unlock()
	return append(Builtin(), registered...)
}

// Run runs checks in order. A check that panics fails instead of crashing
// the doctor.
func Run(ctx context.Context, env Env, checks []Check) Report {
	r := Report{GeneratedAt: time.Now().UTC().Truncate(time.Second), Version: env.Version, OK: true}
	for _, c := range checks {
		res := runOne(ctx, env, c)
		if res.Status == Fail {
			r.OK = false
		}
		r.Results = append(r.Results, res)
	}
	return r
}

func runOne(ctx context.Context, env Env, c Check) (res Result) {
	defer func() {
		if p := recover(); p != nil {
			res = Result{Name: c.Name, Status: Fail, Detail: fmt.Sprintf("check crashed: %v", p)}
		}
	}()
	res = c.Run(ctx, env)
	res.Name = c.Name
	if res.Status == "" {
		res.Status = OK
	}
	return res
}

// Print writes the report for humans.
func (r Report) Print(w io.Writer) {
	for _, res := range r.Results {
		fmt.Fprintf(w, "[%-4s] %-16s %s\n", res.Status, res.Name, res.Detail)
		if res.Fix != "" && res.Status != OK {
			fmt.Fprintf(w, "       %-16s fix: %s\n", "", res.Fix)
		}
	}
	if r.OK {
		fmt.Fprintln(w, "No failures.")
	} else {
		fmt.Fprintln(w, "Some checks failed.")
	}
}

// WriteBundle writes a zip with report.json and the daemon and hook logs
// (already redacted when written, PLAN.md §10.7) to path. logs/crash.log,
// which the Go runtime writes unredacted (a panic value may hold a prompt
// or a URL), goes through [RedactCrashLog] first. The bundle holds no
// database, token, spool records or settings, and is never uploaded.
func WriteBundle(path string, r Report, env Env) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	ok := false
	defer func() {
		if !ok {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	w, err := zw.Create("report.json")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	logs, _ := filepath.Glob(filepath.Join(env.Paths.Logs, "*.log*"))
	sort.Strings(logs)
	for _, l := range logs {
		add := addFile
		if strings.HasPrefix(filepath.Base(l), "crash.log") {
			add = addCrashLog
		}
		if err := add(zw, "logs/"+filepath.Base(l), l); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	ok = true
	return f.Close()
}

func addFile(zw *zip.Writer, name, path string) error {
	src, err := os.Open(path)
	if err != nil {
		return nil // rotated away meanwhile
	}
	defer src.Close()
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return err
}

func addCrashLog(zw *zip.Writer, name, path string) error {
	src, err := os.Open(path)
	if err != nil {
		return nil // rotated away meanwhile
	}
	defer src.Close()
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	return RedactCrashLog(w, src)
}

// crashKeep are the crash-log lines kept as they are: goroutine headers,
// stack frames ("pkg.fn(0x1, 0x2)", "\t/path/file.go:12 +0x1f"), "created
// by" lines, runtime errors (no user data) and signal lines.
var crashKeep = regexp.MustCompile(`^(goroutine \d+ .*:|\t.*\.(go|s):\d+( \+0x[0-9a-f]+)?|[\w./*()\[\],-]+\(([0-9a-fx, .{}?]|\.\.\.)*\)|created by [\w./*()\[\],-]+( in goroutine \d+)?|panic: runtime error: .*|fatal error: .*|\[signal [\w ]+ code=0x[0-9a-f]+ addr=0x[0-9a-f]+ pc=0x[0-9a-f]+\]|(rax|rbx|rcx|rdx|rdi|rsi|rbp|rsp|r\d+|rip|rflags|cs|fs|gs|x\d+|lr|sp|pc|fault|pstate) +0x[0-9a-f]+|exit status \d+|)$`)

// RedactCrashLog copies a Go crash log from r to w, keeping only goroutine
// headers, stack frames and runtime error lines. Every other line, such as
// "panic: <value>" (a panic value may hold a prompt, a URL or a token) or
// stray output, is replaced by "[REDACTED]".
func RedactCrashLog(w io.Writer, r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	bw := bufio.NewWriter(w)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "panic: ") && !strings.HasPrefix(line, "panic: runtime error: "):
			line = "panic: [REDACTED]"
			if strings.HasSuffix(sc.Text(), " [recovered]") {
				line += " [recovered]"
			}
		case !crashKeep.MatchString(line):
			line = "[REDACTED]"
		}
		if _, err := bw.WriteString(line + "\n"); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		// A line longer than the buffer: stop there rather than copy it.
		if _, werr := bw.WriteString("[REDACTED: rest of the crash log]\n"); werr != nil {
			return werr
		}
	}
	return bw.Flush()
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, strings.TrimSuffix(word, "s"))
}

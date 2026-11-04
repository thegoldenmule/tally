// Package hook is the `tally hook` fast path (WP A, PLAN.md §4.3): Claude
// Code runs it on every registered hook event with the event JSON on stdin.
// It redacts the payload, enriches it with git state read from disk, writes
// one spool record atomically and, on SessionStart only, makes sure the
// daemon is running. It opens no database and no network connection.
//
// Hard rules: it always exits 0, never writes to stdout or stderr (stdout is
// injected into Claude's context on SessionStart and UserPromptSubmit), and
// it finishes far inside SessionEnd's 1.5 s budget (the target is the §2
// budget: p95 < 30 ms on macOS/Linux, < 60 ms on Windows). Errors go to the
// size-capped <data>/logs/hook-errors.log.
//
// Keep the imports light: this package may depend only on the standard
// library, internal/spool, internal/runtime and oklog/ulid (a test enforces
// it), because package init work of heavy dependencies runs on every hook.
package hook

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
)

// EventSessionStart is the only event on which the hook starts the daemon.
const EventSessionStart = "SessionStart"

// EnvNoDaemon, when "1", stops `tally hook` from starting the daemon on
// SessionStart. Tests, benchmarks and CI set it so a test binary never
// spawns (or kickstarts) a daemon; hooks.json never sets it.
const EnvNoDaemon = "TALLY_HOOK_NO_DAEMON"

// DefaultEnsureTimeout bounds how long the hook waits for EnsureDaemon.
// SessionStart is sync with timeout 5 s; the spawn itself takes milliseconds.
const DefaultEnsureTimeout = 2 * time.Second

// Options configures one hook run. Zero values select the real process
// environment; tests replace them.
type Options struct {
	// DataDir is the tally data directory (--data-dir from hooks.json).
	DataDir string
	// PluginVersion is --plugin-version from hooks.json.
	PluginVersion string
	// HookVersion is the version of this binary.
	HookVersion string
	// Stdin is the hook payload (default os.Stdin).
	Stdin io.Reader
	// LookupEnv reads the environment (default os.LookupEnv).
	LookupEnv func(string) (string, bool)
	// Now is the clock (default time.Now).
	Now func() time.Time
	// PID and PPID default to os.Getpid and os.Getppid.
	PID, PPID int
	// FindGit is the git enrichment (default [FindGit]).
	FindGit func(cwd string) *spool.Git
	// EnsureDaemon starts the daemon on SessionStart (default
	// runtime.EnsureDaemon, implemented by WP D).
	EnsureDaemon func(runtime.Paths) error
	// EnsureTimeout bounds EnsureDaemon (default [DefaultEnsureTimeout]).
	EnsureTimeout time.Duration
}

func (o *Options) defaults() {
	if o.Stdin == nil {
		o.Stdin = os.Stdin
	}
	if o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.PID == 0 {
		o.PID = os.Getpid()
	}
	if o.PPID == 0 {
		o.PPID = os.Getppid()
	}
	if o.FindGit == nil {
		o.FindGit = FindGit
	}
	if o.EnsureDaemon == nil {
		o.EnsureDaemon = runtime.EnsureDaemon
	}
	if o.EnsureTimeout == 0 {
		o.EnsureTimeout = DefaultEnsureTimeout
	}
}

// Result describes what a run did.
type Result struct {
	// Skipped is true when TALLY_CHILD=1 stopped the run.
	Skipped bool
	// Path is the incoming spool file, when one was written.
	Path string
	// Record is the record written.
	Record *spool.Record
	// EnsuredDaemon is true when EnsureDaemon was called.
	EnsuredDaemon bool
}

// Run executes the fast path once. It never panics; every error is appended
// to logs/hook-errors.log and also returned (callers ignore it: the process
// exits 0 regardless).
func Run(o Options) (res Result, err error) {
	o.defaults()
	paths := runtime.NewPaths(o.DataDir, exeSuffix())
	var event, session string
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("hook: panic: %v", p)
		}
		if err != nil && filepath.IsAbs(o.DataDir) { // without a usable data dir there is nowhere to log
			logError(paths.HookErrorsLog, errorLine{At: o.Now().UTC(), Event: event, SessionID: session, Error: err.Error()})
		}
	}()

	if v, _ := o.LookupEnv(runtime.EnvChild); v == "1" {
		return Result{Skipped: true}, nil
	}
	if o.DataDir == "" {
		return res, errors.New("hook: no data directory (--data-dir or TALLY_DATA_DIR)")
	}
	if !filepath.IsAbs(o.DataDir) {
		// A relative dir would put spool files (with prompts) in whatever
		// repo Claude runs in. Write nothing.
		return res, fmt.Errorf("hook: data directory %q is not absolute", o.DataDir)
	}

	raw, truncated, err := readStdin(o.Stdin)
	receivedAt := o.Now().UTC()
	if err != nil && len(raw) == 0 {
		return res, fmt.Errorf("hook: read stdin: %w", err)
	}
	red, err := Redact(raw, truncated)
	if err != nil {
		return res, err
	}
	event, session = red.Event, red.SessionID

	id, err := ulid.New(ulid.Timestamp(receivedAt), rand.Reader)
	if err != nil {
		return res, fmt.Errorf("hook: ulid: %w", err)
	}
	rec := &spool.Record{
		SpoolV:        spool.Version,
		ID:            id.String(),
		ReceivedAt:    receivedAt,
		HookVersion:   o.HookVersion,
		PluginVersion: o.PluginVersion,
		OS:            goruntime.GOOS,
		PID:           o.PID,
		PPID:          o.PPID,
		Env:           allowedEnv(o.LookupEnv),
		Git:           o.FindGit(red.Cwd),
		Payload:       red.Payload,
		Text:          red.Text,
	}
	res.Record = rec
	var errs []error
	if truncated {
		errs = append(errs, fmt.Errorf("hook: stdin exceeded %d bytes; payload truncated", spool.MaxStdinBytes))
	}
	if verr := rec.Validate(); verr != nil {
		// Write it anyway: the ingester quarantines it, keeping the evidence.
		errs = append(errs, verr)
	}
	res.Path, err = spool.Write(paths.Spool, rec)
	if err != nil {
		errs = append(errs, err)
	}

	if event == EventSessionStart {
		res.EnsuredDaemon = true
		if err := ensureDaemon(o.EnsureDaemon, paths, o.EnsureTimeout); err != nil {
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

// readStdin reads up to spool.MaxStdinBytes and discards the rest.
func readStdin(r io.Reader) (data []byte, truncated bool, err error) {
	data, err = io.ReadAll(io.LimitReader(r, spool.MaxStdinBytes+1))
	if len(data) > spool.MaxStdinBytes {
		data, truncated = data[:spool.MaxStdinBytes], true
		_, _ = io.Copy(io.Discard, r)
	}
	return data, truncated, err
}

// allowedEnv returns the set variables of spool.EnvAllowlist.
func allowedEnv(lookup func(string) (string, bool)) map[string]string {
	env := make(map[string]string, len(spool.EnvAllowlist))
	for _, k := range spool.EnvAllowlist {
		if k == spool.ForbiddenEnv {
			continue
		}
		if v, ok := lookup(k); ok {
			env[k] = v
		}
	}
	return env
}

// ensureDaemon calls fn, recovering panics and giving up after timeout (the
// call keeps running; the process exit ends it).
func ensureDaemon(fn func(runtime.Paths) error, p runtime.Paths, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- fmt.Errorf("hook: EnsureDaemon panic: %v", v)
			}
		}()
		done <- fn(p)
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("hook: ensure daemon: %w", err)
		}
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("hook: ensure daemon: no answer after %s", timeout)
	}
}

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// Args are the hook's command-line arguments, as rendered into hooks.json.
type Args struct {
	DataDir       string
	PluginVersion string
}

// ParseArgs reads --data-dir and --plugin-version (also in --flag=value
// form) and ignores everything else, so a hooks.json written by a newer
// tally never makes an older hook fail.
func ParseArgs(args []string) Args {
	var a Args
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		var dst *string
		switch name {
		case "--data-dir", "-data-dir":
			dst = &a.DataDir
		case "--plugin-version", "-plugin-version":
			dst = &a.PluginVersion
		default:
			continue
		}
		if !hasVal {
			if i+1 >= len(args) {
				break
			}
			i++
			val = args[i]
		}
		*dst = val
	}
	return a
}

// Main is the entry point used by `tally hook` (and a split tally-hook
// binary): it parses args, resolves the data directory (--data-dir, then
// $TALLY_DATA_DIR, then the platform default) and runs the fast path. A
// data directory that is not absolute writes nothing at all. It never
// panics and never writes to stdout or stderr.
func Main(args []string, version string) {
	defer func() { _ = recover() }()
	if v := os.Getenv(runtime.EnvChild); v == "1" {
		return
	}
	a := ParseArgs(args)
	if a.DataDir == "" {
		a.DataDir = os.Getenv(runtime.EnvDataDir)
	}
	if a.DataDir == "" {
		a.DataDir = defaultDataDir()
	}
	if !filepath.IsAbs(a.DataDir) {
		return
	}
	o := Options{DataDir: a.DataDir, PluginVersion: a.PluginVersion, HookVersion: version}
	if os.Getenv(EnvNoDaemon) == "1" {
		o.EnsureDaemon = func(runtime.Paths) error { return nil }
	}
	_, _ = Run(o)
}

// defaultDataDir asks the runtime package, tolerating its stub.
func defaultDataDir() (dir string) {
	defer func() {
		if recover() != nil {
			dir = ""
		}
	}()
	dir, err := runtime.ResolveDataDir("")
	if err != nil {
		return ""
	}
	return dir
}

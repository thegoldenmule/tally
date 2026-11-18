// Package git is the git commit source (WP K, PLAN.md §7.4): a scanner
// [app.Service] that runs the local git binary over every known repository
// and appends git.commit_seen for the user's own commits. The commits
// projection lives in the projector subpackage.
//
// For each repo it runs, every git_scan and after a Claude Stop in that
// repo:
//
//	git -C <root> log --exclude=refs/stash --exclude=refs/notes/* \
//	    --exclude=refs/prefetch/* --all --since=<last scan> --fixed-strings -i \
//	    --author=<email1> --author=<email2> … --format=<NUL-separated> -z --name-only
//
// When the email set of a repo grows, its next scan reaches back the full
// lookback again. Records that do not parse are skipped and counted; no
// commit text appears in errors, logs, RepoStatus or doctor.
//
// The emails are identity.emails plus `git -C <root> config user.email`
// (which includes the global config). --author is repeated once per
// address. A repo with no known email is skipped and the reason is
// reported (doctor, Settings → Sources): an empty --author would match every
// author.
package git

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/runtime/safefile"
	"github.com/thegoldenmule/tally/internal/sources/git/projector"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// ServiceName is the scanner's app.Service name.
const ServiceName = "git-scanner"

// Defaults for [Options].
const (
	// DefaultLookback is how far back the first scan of a repo reaches.
	DefaultLookback = 30 * 24 * time.Hour
	// DefaultTimeout bounds one git log run.
	DefaultTimeout = 60 * time.Second
	// overlap is subtracted from the last scan time, so commits whose
	// committer date is slightly behind the scan (clock skew, amend) are
	// still seen; event ids deduplicate the overlap.
	overlap = time.Hour
	// debounce coalesces the Stops of a burst into one scan.
	debounce = 2 * time.Second
	batch    = 256
)

// Skip reasons reported in [RepoStatus.Skipped].
const (
	SkipIgnored = "ignored by the user"
	SkipMissing = "repository root not found"
	// SkipNotLocal is a root that is not an absolute local path on this OS
	// (relative, another OS's form, or a UNC share): git never runs there.
	SkipNotLocal = "repository root is not a local absolute path"
	SkipNoEmail  = "no author email known: add one under identity emails (Settings → Sources) or set git config user.email"
)

// Options configures a [Scanner].
type Options struct {
	// Appender receives git.commit_seen events. Required.
	Appender store.Appender
	// Read is a read handle on the projections (repos, commits). Required.
	Read db.DBTX
	// Emails returns identity.emails (nil: none).
	Emails func() []string
	// Interval returns the git_scan setting (default 15 min).
	Interval func() time.Duration
	// RepoEmail returns `git -C <root> config user.email` (default
	// [Scanner.RepoEmail]: the same git binary and environment as the scan).
	RepoEmail func(ctx context.Context, root string) string
	// Git is the git binary, resolved with exec.LookPath (default "git" on
	// PATH; a .cmd/.bat shim is refused on Windows).
	Git string
	// Lookback bounds the first scan of a repo (default [DefaultLookback]).
	Lookback time.Duration
	// Timeout bounds one git log run (default [DefaultTimeout]).
	Timeout time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Logger (default slog.Default()). Commit subjects are never logged.
	Logger *slog.Logger
}

// RepoStatus is the scanner's view of one repo.
type RepoStatus struct {
	RepoID string `json:"repo_id"`
	Root   string `json:"root"`
	Name   string `json:"name"`
	// Emails are the author emails of the last scan.
	Emails []string `json:"emails"`
	// LastScan is when the last successful scan started.
	LastScan *time.Time `json:"last_scan,omitempty"`
	// Commits is the number of commits seen since the daemon started.
	Commits int `json:"commits"`
	// Skipped says why the repo is not scanned (empty when it is).
	Skipped string `json:"skipped,omitempty"`
	// Error is the last scan error (never repository content).
	Error string `json:"error,omitempty"`
	// Malformed counts log records that did not parse and were skipped.
	Malformed int `json:"malformed"`
	// NoFileNames is set for a partial clone that may lack trees: its
	// commits are scanned without changed-file lists, which would need a
	// fetch from the remote ([TreesMayBeMissing]).
	NoFileNames bool `json:"no_file_names,omitempty"`
}

// Report is the scanner's state, served by GET /control/diagnostics for
// `tally doctor`.
type Report struct {
	Scans int          `json:"scans"`
	Repos []RepoStatus `json:"repos"`
}

// Scanner is the git commit scanner [app.Service].
type Scanner struct {
	opts Options

	scanMu sync.Mutex // serializes scans

	mu      sync.Mutex
	status  map[string]*RepoStatus
	last    map[string]time.Time
	emails  map[string][]string // author emails of each repo's last scan
	pending map[string]bool
	scans   int

	wake   chan struct{}
	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

var _ app.Service = (*Scanner)(nil)

// New returns a scanner; call Start to run it.
func New(opts Options) *Scanner {
	if opts.Emails == nil {
		opts.Emails = func() []string { return nil }
	}
	if opts.Interval == nil {
		opts.Interval = func() time.Duration { return 15 * time.Minute }
	}
	if opts.Git == "" {
		opts.Git = "git"
	}
	if opts.Lookback <= 0 {
		opts.Lookback = DefaultLookback
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	s := &Scanner{opts: opts, status: map[string]*RepoStatus{}, last: map[string]time.Time{},
		emails: map[string][]string{}, pending: map[string]bool{}, wake: make(chan struct{}, 1)}
	if s.opts.RepoEmail == nil {
		s.opts.RepoEmail = s.RepoEmail
	}
	return s
}

// Name implements [app.Service].
func (s *Scanner) Name() string { return ServiceName }

// Start implements [app.Service]: it scans every repo at once (in the
// background), then every git_scan.
func (s *Scanner) Start(ctx context.Context) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.cancel != nil {
		return errors.New("git: scanner already started")
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.cancel, s.done = cancel, make(chan struct{})
	go s.run(runCtx, s.done)
	return nil
}

// Stop implements [app.Service].
func (s *Scanner) Stop(ctx context.Context) error {
	s.runMu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel = nil
	s.runMu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Scanner) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	tick := time.NewTimer(0)
	defer tick.Stop()
	var soon <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := safego.DoErr(s.opts.Logger, ServiceName, func() error { return s.ScanAll(ctx) }); err != nil && ctx.Err() == nil {
				s.opts.Logger.Warn("git scan", "err", err)
			}
			tick.Reset(s.opts.Interval())
		case <-s.wake:
			if soon == nil {
				soon = time.After(debounce)
			}
		case <-soon:
			soon = nil
			s.mu.Lock()
			ids := make([]string, 0, len(s.pending))
			for id := range s.pending {
				ids = append(ids, id)
			}
			clear(s.pending)
			s.mu.Unlock()
			if err := safego.DoErr(s.opts.Logger, ServiceName, func() error { return s.ScanRepos(ctx, ids...) }); err != nil && ctx.Err() == nil {
				s.opts.Logger.Warn("git scan after stop", "err", err)
			}
		}
	}
}

// Observe is called with every committed batch of events (the store's
// OnAppend). A Claude Stop or StopFailure, or a Codex turn_completed or
// turn_aborted read live (not the first import of a session file), in a
// known repo schedules a scan of that repo. It never blocks.
func (s *Scanner) Observe(envs []events.Envelope) {
	nudge := false
	for _, e := range envs {
		repoID := ""
		switch e.Type {
		case events.TypeClaudeHook:
			h, err := events.DecodeAs[events.ClaudeHookV1](events.Default, e)
			if err != nil || (h.HookEvent != "Stop" && h.HookEvent != "StopFailure") {
				continue
			}
			repoID = h.RepoID
		case events.TypeCodexRolloutSeen:
			if e.Source == events.SourceBackfill {
				continue // history: the periodic scan covers it
			}
			c, err := events.DecodeAs[events.CodexRolloutSeenV1](events.Default, e)
			if err != nil || (c.Kind != events.CodexKindTurnCompleted && c.Kind != events.CodexKindTurnAborted) {
				continue
			}
			repoID = c.RepoID
			if repoID == "" && c.RepoRoot != "" {
				repoID = model.RepoIDForRoot(c.RepoRoot)
			}
		default:
			continue
		}
		if repoID == "" {
			continue
		}
		s.mu.Lock()
		s.pending[repoID] = true
		s.mu.Unlock()
		nudge = true
	}
	if nudge {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// Report returns the scanner's state, repos sorted by root.
func (s *Scanner) Report() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := Report{Scans: s.scans, Repos: make([]RepoStatus, 0, len(s.status))}
	for _, st := range s.status {
		c := *st
		c.Emails = slices.Clone(st.Emails)
		r.Repos = append(r.Repos, c)
	}
	slices.SortFunc(r.Repos, func(a, b RepoStatus) int { return strings.Compare(a.Root, b.Root) })
	return r
}

// ScanAll scans every known repo.
func (s *Scanner) ScanAll(ctx context.Context) error {
	return s.scan(ctx, nil)
}

// ScanRepos scans the given repos (ids unknown to the repos projection are
// ignored).
func (s *Scanner) ScanRepos(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.scan(ctx, ids)
}

func (s *Scanner) scan(ctx context.Context, only []string) error {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	all, err := repos.List(ctx, s.opts.Read)
	if err != nil {
		return err
	}
	links, err := db.New(s.opts.Read).CurrentWorktreeLinks(ctx)
	if err != nil {
		return err
	}
	current := make(map[string]db.WorktreeLink, len(links))
	for _, l := range links {
		current[l.WorktreeRepoID] = l
	}
	known := make(map[string]model.Repo, len(all))
	for _, r := range all {
		known[r.ID] = r
	}
	var errs []error
	for _, r := range all {
		if only != nil && !slices.Contains(only, r.ID) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A panic in one repo's scan (output that trips a parser bug) is
		// recovered and recorded as that repo's error; the others go on.
		err := safego.DoErr(s.opts.Logger, ServiceName, func() error {
			target, changed, err := s.reconcileWorktree(ctx, r, current[r.ID], known)
			if err != nil {
				return err
			}
			return s.scanRepo(ctx, target, r, changed)
		})
		if safego.IsPanic(err) {
			s.setStatus(r, func(st *RepoStatus) { st.Skipped, st.Error = "", err.Error() })
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Name, err))
		}
	}
	s.mu.Lock()
	s.scans++
	s.mu.Unlock()
	return errors.Join(errs...)
}

// Emails returns the author emails for a repo: identity.emails plus the
// repo's git user.email, lower-cased, de-duplicated, sorted.
func Emails(identity []string, repoEmail string) []string {
	var out []string
	for _, e := range append(slices.Clone(identity), repoEmail) {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" && strings.Contains(e, "@") && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Scanner) setStatus(r model.Repo, f func(*RepoStatus)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status[r.ID]
	if st == nil {
		st = &RepoStatus{RepoID: r.ID, Emails: []string{}}
		s.status[r.ID] = st
	}
	st.Root, st.Name = r.Root, r.Name
	f(st)
}

func (s *Scanner) scanRepo(ctx context.Context, r, checkout model.Repo, changed bool) error {
	if changed {
		// Remember the full-lookback requirement through skipped and failed scans.
		// A path can lose its link one scan before a replacement clone appears.
		s.mu.Lock()
		s.last[checkout.ID] = time.Time{}
		s.mu.Unlock()
	}
	skip := func(reason string) error {
		s.setStatus(checkout, func(st *RepoStatus) { st.Skipped, st.Error, st.Emails = reason, "", []string{} })
		return nil
	}
	if r.Ignored {
		return skip(SkipIgnored)
	}
	if !safefile.LocalAbs(r.Root) {
		return skip(SkipNotLocal)
	}
	if !scanRootExists(r.Root) {
		return skip(SkipMissing)
	}
	repoEmail := s.opts.RepoEmail(ctx, checkout.Root)
	if repoEmail == "" {
		repoEmail = checkout.UserEmail
	}
	if repoEmail == "" {
		repoEmail = r.UserEmail
	}
	emails := Emails(s.opts.Emails(), repoEmail)
	if len(emails) == 0 {
		return skip(SkipNoEmail)
	}
	git, err := s.gitBinary()
	if err != nil {
		s.setStatus(checkout, func(st *RepoStatus) { st.Skipped, st.Error, st.Emails = "", err.Error(), emails })
		return err
	}
	start := s.opts.Now()
	s.mu.Lock()
	last, scanned := s.last[checkout.ID]
	prev := s.emails[checkout.ID]
	s.mu.Unlock()
	since := start.Add(-s.opts.Lookback)
	switch {
	case scanned && last.IsZero(): // First successful scan after a link transition.
	case scanned && grew(prev, emails):
		// A new address may have authored commits before the last scan:
		// look back the full window again.
	case scanned:
		since = last.Add(-overlap)
	default:
		if lt, err := projector.LatestCommitterTime(ctx, s.opts.Read, r.ID); err == nil && !lt.IsZero() && lt.After(since) {
			since = lt.Add(-overlap)
		}
	}
	commits, malformed, err := s.Log(ctx, git, r, since, emails)
	if err == nil {
		err = s.append(ctx, r.ID, commits)
	}
	if err != nil {
		s.setStatus(checkout, func(st *RepoStatus) { st.Skipped, st.Error, st.Emails = "", err.Error(), emails })
		return err
	}
	s.mu.Lock()
	s.last[checkout.ID] = start
	s.emails[checkout.ID] = emails
	s.mu.Unlock()
	at := start.UTC()
	s.setStatus(checkout, func(st *RepoStatus) {
		st.Skipped, st.Error, st.Emails, st.LastScan = "", "", emails, &at
		st.Commits += len(commits)
		st.Malformed += malformed
		st.NoFileNames = NoFileNames(r.Root)
	})
	return nil
}

// grew reports whether cur holds an address prev does not.
func grew(prev, cur []string) bool {
	for _, e := range cur {
		if !slices.Contains(prev, e) {
			return true
		}
	}
	return false
}

// gitBinary resolves the scanner's git executable ([ResolveBinary]).
func (s *Scanner) gitBinary() (string, error) { return ResolveBinary(s.opts.Git) }

// ResolveBinary resolves the git executable name (usually "git") with
// exec.LookPath. On Windows a .cmd or .bat shim is refused: it would run
// through cmd.exe, which parses the arguments again. Every daemon-side git
// call (the scanner, the claude ingester's repo details) uses it with
// [Env].
func ResolveBinary(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New("git: the git binary was not found")
	}
	if goruntime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".cmd", ".bat":
			return "", errors.New("git: refusing a .cmd/.bat git shim; put git.exe on PATH")
		}
	}
	return p, nil
}

// commitMarker starts each commit in the log output. It is a token no path
// can equal: git paths are repo-relative and never start with "/".
const commitMarker = "/tally-commit"

// logFormat is NUL-separated; with -z the file names are NUL-terminated
// too. NUL cannot occur in a subject or a path, so no subject can break the
// parse (newlines and control characters included).
const logFormat = "--format=" + commitMarker + "%x00%H%x00%aI%x00%cI%x00%ae%x00%s%x00"

// Args returns the git arguments of a scan. emails must not be empty:
// without --author git log returns every author's commits. Stash, notes and
// prefetch refs are excluded from --all: they are not commits the user made
// on a branch.
func Args(root string, since time.Time, emails []string) ([]string, error) {
	if len(emails) == 0 {
		return nil, errors.New("git: refusing to run git log without --author")
	}
	args := []string{"-c", "core.quotepath=false", "-c", "log.showSignature=false", "-C", root, "log",
		"--exclude=refs/stash", "--exclude=refs/notes/*", "--exclude=refs/prefetch/*", "--all",
		"--since=" + since.UTC().Format(time.RFC3339), "--fixed-strings", "--regexp-ignore-case"}
	for _, e := range emails {
		if e == "" {
			return nil, errors.New("git: refusing an empty --author")
		}
		args = append(args, "--author=<"+e+">")
	}
	return append(args, logFormat, "-z", "--name-only", "--no-color", "--no-renames"), nil
}

// argsWithoutNames is [Args] without --name-only, for a partial clone that
// may lack trees ([TreesMayBeMissing]): the commits keep no file list.
func argsWithoutNames(root string, since time.Time, emails []string) ([]string, error) {
	args, err := Args(root, since, emails)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(args, func(a string) bool { return a == "--name-only" }), nil
}

// Log runs git log (the binary git) for one repo and parses its commits;
// malformed counts the records it skipped. In a partial clone that may
// lack trees ([TreesMayBeMissing]) it leaves out --name-only, so git never
// fetches from the promisor remote (GIT_NO_LAZY_FETCH, set by [Env], is
// ignored by git before 2.44), and the commits have no file list.
func (s *Scanner) Log(ctx context.Context, git string, r model.Repo, since time.Time, emails []string) ([]model.Commit, int, error) {
	argsFn := Args
	if NoFileNames(r.Root) {
		argsFn = argsWithoutNames
	}
	args, err := argsFn(r.Root, since, emails)
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, args...)
	cmd.Env = gitEnv()
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		// git's output is not echoed: errors carry no repository content.
		return nil, 0, fmt.Errorf("git log failed: %w", err)
	}
	commits, malformed := parseLog(r.ID, out)
	return commits, malformed, nil
}

// RepoEmail runs `git -C <root> config user.email` (which includes the
// global config) with the scanner's git binary and environment; "" when it
// fails. It is the default [Options.RepoEmail].
func (s *Scanner) RepoEmail(ctx context.Context, root string) string {
	git, err := s.gitBinary()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, "-C", root, "config", "user.email")
	cmd.Env = gitEnv()
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// gitEnv is the environment for git ([Env]).
func gitEnv() []string { return Env() }

// Env is the environment for git: the daemon's, never prompting, never
// fetching lazily from a partial clone's promisor remote
// (GIT_NO_LAZY_FETCH=1, git 2.44 and later), without
// a pager and without any GIT_* variable except where the user keeps their
// global and system config and git's own helpers (GIT_CONFIG_GLOBAL,
// GIT_CONFIG_SYSTEM, GIT_CONFIG_NOSYSTEM, GIT_EXEC_PATH). The rest could
// point git at another repository (GIT_DIR, GIT_WORK_TREE, …), inject
// config (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT/KEY_n/VALUE_n) or run or
// write something (GIT_EXTERNAL_DIFF, GIT_SSH_COMMAND, GIT_TRACE, …), and a
// lazily spawned daemon inherits whatever environment its Claude session
// had.
func Env() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k = strings.ToUpper(k); {
		case k == "PAGER":
			continue
		case k == "GIT_CONFIG_GLOBAL", k == "GIT_CONFIG_SYSTEM", k == "GIT_CONFIG_NOSYSTEM", k == "GIT_EXEC_PATH":
		case strings.HasPrefix(k, "GIT_"):
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C")
}

// parseLog is the log parser; tests replace it to inject a panic.
var parseLog = ParseLog

var shaRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// token returns a NUL-separated output token without the newline git puts
// between a commit header and its file list.
func token(s string) string { return strings.TrimLeft(s, "\r\n") }

// ParseLog parses the output of git log with [logFormat], -z and
// --name-only. A record that does not parse is skipped and counted; its
// text never appears in an error or a log.
func ParseLog(repoID string, out []byte) (commits []model.Commit, malformed int) {
	toks := strings.Split(string(out), "\x00")
	for i := 0; i < len(toks); i++ {
		if token(toks[i]) != commitMarker {
			continue
		}
		if i+5 >= len(toks) {
			malformed++
			break
		}
		f := toks[i+1 : i+6]
		i += 5
		at, aerr := time.Parse(time.RFC3339, f[1])
		ct, cerr := time.Parse(time.RFC3339, f[2])
		if !shaRe.MatchString(f[0]) || aerr != nil || cerr != nil {
			malformed++
			continue
		}
		c := model.Commit{RepoID: repoID, SHA: f[0], AuthorTime: at.UTC(), CommitterTime: ct.UTC(),
			AuthorEmail: strings.ToLower(f[3]), Subject: f[4], FilesChanged: []string{}}
		for i+1 < len(toks) && token(toks[i+1]) != commitMarker {
			i++
			if p := token(toks[i]); p != "" && !slices.Contains(c.FilesChanged, p) {
				c.FilesChanged = append(c.FilesChanged, p)
			}
		}
		commits = append(commits, c)
	}
	return commits, malformed
}

// CommitEventID is the event id of a commit: stable, so rescans and
// several identities append nothing new.
func CommitEventID(repoID, sha string) string { return "git:" + repoID + ":" + sha }

func (s *Scanner) append(ctx context.Context, repoID string, commits []model.Commit) error {
	for len(commits) > 0 {
		n := min(len(commits), batch)
		drafts := make([]events.Draft, 0, n)
		for _, c := range commits[:n] {
			d, err := events.NewDraft(events.RepoStream(repoID), events.GitCommitSeenV1{Commit: c}, events.Meta{
				ID: CommitEventID(repoID, c.SHA), OccurredAt: c.AuthorTime, Source: events.SourceGit})
			if err != nil {
				return err
			}
			drafts = append(drafts, d)
		}
		if _, err := s.opts.Appender.Append(ctx, drafts); err != nil {
			return err
		}
		commits = commits[n:]
	}
	return nil
}

// Package git is the git commit source (WP K, PLAN.md §7.4): a scanner
// [app.Service] that runs the local git binary over every known repository
// and appends git.commit_seen for the user's own commits. The commits
// projection lives in the projector subpackage.
//
// For each repo it runs, every git_scan and after a Claude Stop in that
// repo:
//
//	git -C <root> log --all --since=<last scan> --fixed-strings -i \
//	    --author=<email1> --author=<email2> … --format=… --name-only
//
// The emails are identity.emails plus `git -C <root> config user.email`
// (which includes the global config). --author is repeated once per
// address. A repo with no known email is skipped and the reason is
// reported (doctor, Sources page): an empty --author would match every
// author.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"tally/internal/app"
	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections/repos"
	"tally/internal/sources/claude"
	"tally/internal/sources/git/projector"
	"tally/internal/store"
	"tally/internal/store/db"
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
	SkipNoEmail = "no author email known: add one under identity emails (Sources page) or set git config user.email"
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
	// claude.UserEmail).
	RepoEmail func(ctx context.Context, root string) string
	// Git is the git binary (default "git" on PATH).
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
	// Error is the last scan error.
	Error string `json:"error,omitempty"`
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
	if opts.RepoEmail == nil {
		opts.RepoEmail = claude.UserEmail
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
	return &Scanner{opts: opts, status: map[string]*RepoStatus{}, last: map[string]time.Time{},
		pending: map[string]bool{}, wake: make(chan struct{}, 1)}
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
			if err := s.ScanAll(ctx); err != nil && ctx.Err() == nil {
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
			if err := s.ScanRepos(ctx, ids...); err != nil && ctx.Err() == nil {
				s.opts.Logger.Warn("git scan after stop", "err", err)
			}
		}
	}
}

// Observe is called with every committed batch of events (the store's
// OnAppend). A Claude Stop or StopFailure in a known repo schedules a scan
// of that repo. It never blocks.
func (s *Scanner) Observe(envs []events.Envelope) {
	nudge := false
	for _, e := range envs {
		if e.Type != events.TypeClaudeHook {
			continue
		}
		h, err := events.DecodeAs[events.ClaudeHookV1](events.Default, e)
		if err != nil || h.RepoID == "" || (h.HookEvent != "Stop" && h.HookEvent != "StopFailure") {
			continue
		}
		s.mu.Lock()
		s.pending[h.RepoID] = true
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
	var errs []error
	for _, r := range all {
		if only != nil && !slices.Contains(only, r.ID) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.scanRepo(ctx, r); err != nil {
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

func (s *Scanner) scanRepo(ctx context.Context, r model.Repo) error {
	skip := func(reason string) error {
		s.setStatus(r, func(st *RepoStatus) { st.Skipped, st.Error, st.Emails = reason, "", []string{} })
		return nil
	}
	if r.Ignored {
		return skip(SkipIgnored)
	}
	if fi, err := os.Stat(r.Root); err != nil || !fi.IsDir() {
		return skip(SkipMissing)
	}
	repoEmail := s.opts.RepoEmail(ctx, r.Root)
	if repoEmail == "" {
		repoEmail = r.UserEmail
	}
	emails := Emails(s.opts.Emails(), repoEmail)
	if len(emails) == 0 {
		return skip(SkipNoEmail)
	}
	start := s.opts.Now()
	s.mu.Lock()
	last, ok := s.last[r.ID]
	s.mu.Unlock()
	since := start.Add(-s.opts.Lookback)
	if ok {
		since = last.Add(-overlap)
	} else if lt, err := projector.LatestCommitterTime(ctx, s.opts.Read, r.ID); err == nil && !lt.IsZero() && lt.After(since) {
		since = lt.Add(-overlap)
	}
	commits, err := s.Log(ctx, r, since, emails)
	if err == nil {
		err = s.append(ctx, r.ID, commits)
	}
	if err != nil {
		s.setStatus(r, func(st *RepoStatus) { st.Skipped, st.Error, st.Emails = "", err.Error(), emails })
		return err
	}
	s.mu.Lock()
	s.last[r.ID] = start
	s.mu.Unlock()
	at := start.UTC()
	s.setStatus(r, func(st *RepoStatus) {
		st.Skipped, st.Error, st.Emails, st.LastScan = "", "", emails, &at
		st.Commits += len(commits)
	})
	return nil
}

// logFormat separates commits with RS and fields with US; --name-only lists
// the changed files after each header.
const logFormat = "--format=%x1e%H%x1f%aI%x1f%cI%x1f%ae%x1f%s"

// Args returns the git arguments of a scan. emails must not be empty:
// without --author git log returns every author's commits.
func Args(root string, since time.Time, emails []string) ([]string, error) {
	if len(emails) == 0 {
		return nil, errors.New("git: refusing to run git log without --author")
	}
	args := []string{"-c", "core.quotepath=false", "-c", "log.showSignature=false", "-C", root, "log", "--all",
		"--since=" + since.UTC().Format(time.RFC3339), "--fixed-strings", "--regexp-ignore-case"}
	for _, e := range emails {
		if e == "" {
			return nil, errors.New("git: refusing an empty --author")
		}
		args = append(args, "--author=<"+e+">")
	}
	return append(args, logFormat, "--name-only", "--no-color", "--no-renames"), nil
}

// Log runs git log for one repo and parses its commits.
func (s *Scanner) Log(ctx context.Context, r model.Repo, since time.Time, emails []string) ([]model.Commit, error) {
	args, err := Args(r.Root, since, emails)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.opts.Git, args...)
	cmd.Env = gitEnv()
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("git log: %w: %s", err, msg)
	}
	return ParseLog(r.ID, out)
}

// gitEnv is the environment for git: the daemon's, without variables that
// would point git at another repository, and never prompting.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_PAGER", "PAGER":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

// ParseLog parses the output of git log with [logFormat] and --name-only.
func ParseLog(repoID string, out []byte) ([]model.Commit, error) {
	var commits []model.Commit
	for _, rec := range bytes.Split(out, []byte{0x1e}) {
		rec = bytes.Trim(rec, "\r\n")
		if len(rec) == 0 {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(rec), "\r\n", "\n"), "\n")
		f := strings.SplitN(lines[0], "\x1f", 5)
		if len(f) != 5 {
			return nil, fmt.Errorf("git: unexpected log record %q", lines[0])
		}
		at, err := time.Parse(time.RFC3339, f[1])
		if err != nil {
			return nil, fmt.Errorf("git: author date: %w", err)
		}
		ct, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, fmt.Errorf("git: committer date: %w", err)
		}
		c := model.Commit{RepoID: repoID, SHA: f[0], AuthorTime: at.UTC(), CommitterTime: ct.UTC(),
			AuthorEmail: strings.ToLower(f[3]), Subject: f[4], FilesChanged: []string{}}
		for _, l := range lines[1:] {
			if l = strings.TrimSpace(l); l != "" && !slices.Contains(c.FilesChanged, l) {
				c.FilesChanged = append(c.FilesChanged, l)
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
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

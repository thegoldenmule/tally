package doctorchecks

// WP K checks: transcript backfill and the git scanner. Both read the
// running daemon's in-process counters (GET /control/diagnostics).

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
)

func diagnostics(ctx context.Context, env doctor.Env) (compose.Diagnostics, *doctor.Result) {
	var dg compose.Diagnostics
	c, err := client.Connect(env.Paths)
	if err != nil {
		return dg, &doctor.Result{Status: doctor.Skip, Detail: "daemon not running; counters unavailable"}
	}
	if err := c.Do(ctx, "GET", "/control/diagnostics", &dg); err != nil {
		return dg, &doctor.Result{Status: doctor.Warn, Detail: err.Error()}
	}
	return dg, nil
}

func checkTranscripts(ctx context.Context, env doctor.Env) doctor.Result {
	dg, res := diagnostics(ctx, env)
	if res != nil {
		return *res
	}
	return TranscriptsResult(dg)
}

// TranscriptsResult judges the backfill counters: unknown or oversized
// lines mean the transcript format changed (parsing is best-effort).
func TranscriptsResult(dg compose.Diagnostics) doctor.Result {
	b := dg.Backfill
	if b == nil {
		return doctor.Result{Status: doctor.Skip, Detail: "transcript backfill not running"}
	}
	if b.Passes == 0 {
		return doctor.Result{Status: doctor.OK, Detail: "first pass not finished yet"}
	}
	roots := "none found"
	if len(b.Roots) > 0 {
		roots = strings.Join(b.Roots, ", ")
	}
	detail := fmt.Sprintf("since start: %d lines read, %d prompts, %d heartbeats, %d unknown, %d oversized, %d truncated files, %d file errors; roots: %s",
		b.Lines, b.Prompts, b.Heartbeats, b.Unknown, b.Oversized, b.Truncated, b.Errors, roots)
	if b.Skipped > 0 {
		detail += fmt.Sprintf("; %d files skipped after a parser panic", b.Skipped)
	}
	switch {
	case len(b.IgnoredRoots) > 0:
		return doctor.Result{Status: doctor.Warn,
			Detail: detail + "; ignored transcript roots of sessions in the last 30 days, outside Claude Code's projects directories: " + strings.Join(b.IgnoredRoots, ", "),
			Fix:    "transcripts are read only from a <Claude config dir>/projects directory (the daemon's, a session's CLAUDE_CONFIG_DIR, or a non-shallow directory named projects); the warning clears 30 days after the last such session"}
	case b.Errors > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail + "; last error: " + b.LastError, Fix: "check logs/daemon.log"}
	case b.Unknown > 0 || b.Oversized > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail,
			Fix: "a Claude Code update may have changed the transcript format or added a line type tally does not list yet; backfill skips lines it does not understand"}
	}
	return doctor.Result{Status: doctor.OK, Detail: detail}
}

func checkGitScanner(ctx context.Context, env doctor.Env) doctor.Result {
	dg, res := diagnostics(ctx, env)
	if res != nil {
		return *res
	}
	return GitResult(dg)
}

// GitResult reports repos the scanner skips and why (no known author
// email above all: git log never runs without --author).
func GitResult(dg compose.Diagnostics) doctor.Result {
	g := dg.Git
	if g == nil {
		return doctor.Result{Status: doctor.Skip, Detail: "git scanner not running"}
	}
	var noEmail, failed, other, noFiles []string
	scanned := 0
	for _, r := range g.Repos {
		if r.NoFileNames {
			noFiles = append(noFiles, r.Name)
		}
		switch {
		case r.Skipped == gitsrc.SkipNoEmail:
			noEmail = append(noEmail, r.Name)
		case r.Error != "":
			failed = append(failed, r.Name+": "+r.Error)
		case r.Skipped != "":
			other = append(other, r.Name+" ("+r.Skipped+")")
		default:
			scanned++
		}
	}
	sort.Strings(noEmail)
	sort.Strings(failed)
	sort.Strings(other)
	detail := fmt.Sprintf("%d repos scanned", scanned)
	if len(other) > 0 {
		detail += "; skipped: " + strings.Join(other, ", ")
	}
	if len(noFiles) > 0 {
		sort.Strings(noFiles)
		detail += "; partial clones scanned without changed files (listing them would fetch from the remote): " + strings.Join(noFiles, ", ")
	}
	switch {
	case len(noEmail) > 0:
		return doctor.Result{Status: doctor.Warn,
			Detail: detail + "; skipped, no author email known: " + strings.Join(noEmail, ", "),
			Fix:    "add your email under identity emails in Settings → Sources, or run git config user.email in those repos"}
	case len(failed) > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail + "; failed: " + strings.Join(failed, "; "), Fix: "check that git is installed and on PATH"}
	}
	return doctor.Result{Status: doctor.OK, Detail: detail}
}

func checkPanics(ctx context.Context, env doctor.Env) doctor.Result {
	dg, res := diagnostics(ctx, env)
	if res != nil {
		return *res
	}
	return PanicsResult(dg)
}

// PanicsResult reports the panics the daemon's background services
// recovered from since start (security finding M2: one poison input must
// not crash-loop the daemon, but it must not go unnoticed either).
func PanicsResult(dg compose.Diagnostics) doctor.Result {
	if len(dg.Panics) == 0 {
		return doctor.Result{Status: doctor.OK, Detail: "no background service panicked since start"}
	}
	var parts []string
	for _, p := range dg.Panics {
		parts = append(parts, fmt.Sprintf("%s: %d (last %s, %s)", p.Service, p.Panics, p.Last.Format("2006-01-02 15:04:05Z07:00"), p.LastType))
	}
	return doctor.Result{Status: doctor.Warn, Detail: "recovered panics since start: " + strings.Join(parts, "; "),
		Fix: "the offending input was skipped or quarantined; see logs/daemon.log (stack frames, no data) and report a bug"}
}

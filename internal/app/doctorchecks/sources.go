package doctorchecks

// WP K checks: transcript backfill and the git scanner. Both read the
// running daemon's in-process counters (GET /control/diagnostics).

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"tally/internal/app/compose"
	"tally/internal/runtime/client"
	"tally/internal/runtime/doctor"
	gitsrc "tally/internal/sources/git"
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
	switch {
	case b.Errors > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail + "; last error: " + b.LastError, Fix: "check logs/daemon.log"}
	case b.Unknown > 0 || b.Oversized > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail,
			Fix: "a Claude Code update may have changed the transcript format; backfill skips lines it does not understand"}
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
			Fix:    "add your email under identity emails on the Sources page, or run git config user.email in those repos"}
	case len(failed) > 0:
		return doctor.Result{Status: doctor.Warn, Detail: detail + "; failed: " + strings.Join(failed, "; "), Fix: "check that git is installed and on PATH"}
	}
	return doctor.Result{Status: doctor.OK, Detail: detail}
}

package doctorchecks_test

import (
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/app/doctorchecks"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
)

func TestTranscriptsResult(t *testing.T) {
	if r := doctorchecks.TranscriptsResult(compose.Diagnostics{}); r.Status != doctor.Skip {
		t.Fatalf("no backfill: %+v", r)
	}
	ok := &claude.BackfillStats{Passes: 1, Roots: []string{"/home/me/.claude/projects"}}
	ok.Lines, ok.Prompts = 10, 2
	if r := doctorchecks.TranscriptsResult(compose.Diagnostics{Backfill: ok}); r.Status != doctor.OK || !strings.Contains(r.Detail, "2 prompts") {
		t.Fatalf("ok: %+v", r)
	}
	unknown := *ok
	unknown.Unknown = 3
	if r := doctorchecks.TranscriptsResult(compose.Diagnostics{Backfill: &unknown}); r.Status != doctor.Warn || !strings.Contains(r.Detail, "3 unknown") {
		t.Fatalf("unknown lines: %+v", r)
	}
	ignored := *ok
	ignored.IgnoredRoots = []string{"/etc"}
	if r := doctorchecks.TranscriptsResult(compose.Diagnostics{Backfill: &ignored}); r.Status != doctor.Warn || !strings.Contains(r.Detail, "ignored transcript roots") {
		t.Fatalf("ignored roots: %+v", r)
	}
}

func TestGitResult(t *testing.T) {
	if r := doctorchecks.GitResult(compose.Diagnostics{}); r.Status != doctor.Skip {
		t.Fatalf("no scanner: %+v", r)
	}
	rep := &gitsrc.Report{Repos: []gitsrc.RepoStatus{
		{Name: "api", NoFileNames: true}, {Name: "web", Skipped: gitsrc.SkipIgnored},
	}}
	if r := doctorchecks.GitResult(compose.Diagnostics{Git: rep}); r.Status != doctor.OK || !strings.Contains(r.Detail, "1 repos scanned") ||
		!strings.Contains(r.Detail, "web (ignored by the user)") || !strings.Contains(r.Detail, "without changed files (listing them would fetch from the remote): api") {
		t.Fatalf("ok: %+v", r)
	}
	rep.Repos = append(rep.Repos, gitsrc.RepoStatus{Name: "scratch", Skipped: gitsrc.SkipNoEmail})
	if r := doctorchecks.GitResult(compose.Diagnostics{Git: rep}); r.Status != doctor.Warn || !strings.Contains(r.Detail, "no author email known: scratch") || !strings.Contains(r.Fix, "Settings → Sources") {
		t.Fatalf("no email: %+v", r)
	}
}

func TestPanicsResult(t *testing.T) {
	if r := doctorchecks.PanicsResult(compose.Diagnostics{}); r.Status != doctor.OK {
		t.Fatalf("none: %+v", r)
	}
	dg := compose.Diagnostics{Panics: []safego.Stat{{Service: "spool-ingester", Panics: 2, LastType: "string"}}}
	if r := doctorchecks.PanicsResult(dg); r.Status != doctor.Warn || !strings.Contains(r.Detail, "spool-ingester: 2") {
		t.Fatalf("some: %+v", r)
	}
}

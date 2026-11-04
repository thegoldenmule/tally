package integrationproj

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
	"github.com/thegoldenmule/tally/internal/store/db"
)

var t0 = time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC)

func draft(t *testing.T, stream string, at time.Time, data any) events.Draft {
	t.Helper()
	d, err := events.NewDraft(stream, data, events.Meta{Source: events.SourceSystem, OccurredAt: at})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func hookDraft(t *testing.T, session, event, pluginVersion string, at time.Time) events.Draft {
	t.Helper()
	d, err := events.NewDraft(events.SessionStream(session), events.ClaudeHookV1{
		HookEvent: event, SessionID: session, Cwd: "/r", TranscriptPath: "/t",
		HookVersion: pluginVersion, PluginVersion: pluginVersion, ReceivedAt: at, RawBlob: "b",
	}, events.Meta{Source: events.SourceHook, OccurredAt: at})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestProjector(t *testing.T) {
	h := projtest.New(t, New())
	ci := events.ClaudeIntegrationStream
	h.Append(
		draft(t, ci, t0, events.ClaudePluginRenderedV1{Version: "0.3.0", Path: "/d/claude-marketplace"}),
		draft(t, ci, t0.Add(time.Second), events.ClaudePluginInstalledV1{Version: "0.3.0", Scope: "user", CLIVersion: "2.1.317"}),
		draft(t, ci, t0.Add(2*time.Second), events.ClaudeStatusChangedV1{Health: "ok", CLIFound: true, CLIVersion: "2.1.317", Installed: true, Enabled: true, FolderVersion: "0.3.0", RenderedVersion: "0.3.0"}),
		hookDraft(t, "s1", "SessionStart", "0.2.4", t0.Add(3*time.Second)),
		hookDraft(t, "s1", "UserPromptSubmit", "0.2.4", t0.Add(4*time.Second)),
		hookDraft(t, "s2", "SessionStart", "0.3.0", t0.Add(5*time.Second)),
		hookDraft(t, "s2", "SessionEnd", "0.3.0", t0.Add(6*time.Second)),
		hookDraft(t, "s2", "Stop", "0.2.0", t0.Add(5500*time.Millisecond)), // late arrival, older
		hookDraft(t, "s3", "SessionEnd", "0.3.0", t0.Add(7*time.Second)),
		hookDraft(t, "s3", "SessionStart", "0.3.0", t0.Add(8*time.Second)), // resumed
		events.Draft{Stream: ci, Type: events.TypeClaudeStatusChanged, TypeVersion: 9, Source: events.SourceSystem, Data: []byte(`{}`)},
		draft(t, ci, t0.Add(9*time.Second), events.ClaudeStatusChangedV1{Health: "degraded", CLIFound: true, Errors: []string{"Marketplace tally-local failed to load: cache-miss"}, PolicyBlockers: []string{"disableAllHooks"}}),
	)
	q := db.New(h.DB)
	ctx := context.Background()
	row, err := q.GetClaudeIntegration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if row.Health != "degraded" || row.CliFound != 1 || row.Installed != 0 || row.ErrorsJson != `["Marketplace tally-local failed to load: cache-miss"]` ||
		row.PolicyBlockersJson != `["disableAllHooks"]` || row.RenderedVersion != "0.3.0" || row.InstalledCliVersion != "2.1.317" || row.UninstalledAt.Valid {
		t.Errorf("row %+v", row)
	}
	if got := ParseTime(row.StatusChangedAt.String); !got.Equal(t0.Add(9 * time.Second)) {
		t.Errorf("status_changed_at %v", got)
	}

	latest, err := q.LatestClaudePluginSession(ctx)
	if err != nil || latest.SessionID != "s3" || SessionEnded(latest.Ended) {
		t.Errorf("latest %+v %v", latest, err)
	}
	stale, err := q.StaleClaudeSessions(ctx, db.StaleClaudeSessionsParams{CurrentVersion: "0.3.0", Since: FormatTime(t0)})
	if err != nil || len(stale) != 1 || stale[0].SessionID != "s1" || stale[0].PluginVersion != "0.2.4" {
		t.Errorf("stale %+v %v", stale, err)
	}
	// s2 ended; the late, older Stop did not resurrect it or roll its version back.
	all := h.Dump("claude_plugin_sessions")
	for _, r := range all {
		if r[0] == "s2" && (r[1] != "0.3.0" || r[5] != "1") {
			t.Errorf("s2 %v", r)
		}
	}
	if h.Skipped[projections.SkipKey{Projector: Name, Type: events.TypeClaudeStatusChanged}] != 1 {
		t.Errorf("skips %v", h.Skipped)
	}

	// Uninstall, then replay equals incremental.
	h.Append(draft(t, ci, t0.Add(10*time.Second), events.ClaudePluginUninstalledV1{}))
	before := map[string][][]string{}
	for _, tbl := range Tables {
		before[tbl] = h.Dump(tbl)
	}
	h.Rebuild()
	for _, tbl := range Tables {
		if got := h.Dump(tbl); !reflect.DeepEqual(got, before[tbl]) {
			t.Errorf("%s: replay %v != incremental %v", tbl, got, before[tbl])
		}
	}
	if row, _ := q.GetClaudeIntegration(ctx); !row.UninstalledAt.Valid {
		t.Error("uninstalled_at not set")
	}
}

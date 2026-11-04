// Package integrationproj is the Claude integration projector (WP A,
// PLAN.md §5.4 "integration", §11.3). It maintains:
//
//   - claude_integration: one row with the latest status snapshot
//     (integration.claude_status_changed) and the last render, install and
//     uninstall (integration.claude_plugin_*);
//   - claude_plugin_sessions: per Claude session, the latest observed
//     plugin_version and hook_version and whether SessionEnd was seen
//     (claude.hook), the "observed" version signal that finds sessions still
//     running an older plugin.
//
// The tables are created by migration *_a_integration.sql; queries live in
// internal/store/queries/a.sql. claudeplugin's Manager reads them for
// Status (last_event, stale_sessions).
package integrationproj

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name (projection_checkpoints key).
const Name = "claude_integration"

// SchemaVersion bumps whenever the projection's output changes.
const SchemaVersion = 1

// Tables owned by the projector, in creation order.
var Tables = []string{"claude_integration", "claude_plugin_sessions"}

// Session ended markers stored in claude_plugin_sessions.ended.
const (
	sessionLive      int64 = 0 // SessionStart
	sessionEnded     int64 = 1 // SessionEnd
	sessionUnchanged int64 = 2 // any other event: keep the stored value
)

// Projector implements projections.Projector.
type Projector struct{}

var _ projections.Projector = Projector{}

// New returns the projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return SchemaVersion }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{
		events.TypeClaudePluginRendered, events.TypeClaudePluginInstalled,
		events.TypeClaudePluginUninstalled, events.TypeClaudeStatusChanged, events.TypeClaudeHook,
	}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return Tables }

// Apply implements projections.Projector.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env) // shared decode of claude.hook (WP P5-perf)
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx) // prepared statements (WP P5-perf)
	at := sql.NullString{String: FormatTime(env.OccurredAt), Valid: !env.OccurredAt.IsZero()}
	switch p := v.(type) {
	case events.ClaudePluginRenderedV1:
		return q.UpsertClaudeRendered(ctx, db.UpsertClaudeRenderedParams{RenderedVersion: p.Version, RenderedPath: p.Path, RenderedAt: at})
	case events.ClaudePluginInstalledV1:
		return q.UpsertClaudeInstalled(ctx, db.UpsertClaudeInstalledParams{
			InstalledVersion: p.Version, InstalledScope: p.Scope, InstalledCliVersion: p.CLIVersion, InstalledAt: at,
		})
	case events.ClaudePluginUninstalledV1:
		return q.UpsertClaudeUninstalled(ctx, at)
	case events.ClaudeStatusChangedV1:
		errs, err := jsonList(p.Errors)
		if err != nil {
			return err
		}
		blockers, err := jsonList(p.PolicyBlockers)
		if err != nil {
			return err
		}
		return q.UpsertClaudeStatus(ctx, db.UpsertClaudeStatusParams{
			Health: p.Health, CliFound: b2i(p.CLIFound), CliVersion: p.CLIVersion,
			Installed: b2i(p.Installed), Enabled: b2i(p.Enabled), FolderVersion: p.FolderVersion,
			StatusRenderedVersion: p.RenderedVersion, ErrorsJson: errs, PolicyBlockersJson: blockers,
			StatusChangedAt: at,
		})
	case events.ClaudeHookV1:
		if p.SessionID == "" {
			return projections.Skip(fmt.Errorf("claude.hook %s has no session_id", env.ID))
		}
		seen := p.ReceivedAt
		if seen.IsZero() {
			seen = env.OccurredAt
		}
		ended := sessionUnchanged
		switch p.HookEvent {
		case "SessionEnd":
			ended = sessionEnded
		case "SessionStart":
			ended = sessionLive
		}
		return q.UpsertClaudePluginSession(ctx, db.UpsertClaudePluginSessionParams{
			SessionID: p.SessionID, PluginVersion: p.PluginVersion, HookVersion: p.HookVersion,
			SeenAt: FormatTime(seen), Ended: ended,
		})
	}
	return projections.Skip(fmt.Errorf("integrationproj: unexpected %s", env.Type))
}

// FormatTime formats t as stored in the projection's TEXT columns.
func FormatTime(t time.Time) string { return t.UTC().Format(store.TimeLayout) }

// ParseTime parses a projection timestamp; the zero time on error.
func ParseTime(s string) time.Time {
	t, err := time.Parse(store.TimeLayout, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// SessionEnded reports whether a claude_plugin_sessions.ended value means
// SessionEnd was the latest lifecycle event.
func SessionEnded(v int64) bool { return v == sessionEnded }

func jsonList(v []string) (string, error) {
	if v == nil {
		v = []string{}
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

package events

import "github.com/thegoldenmule/tally/internal/model"

// Stream names (PLAN.md §5.1, §5.3). Always build stream names with these
// helpers so every package agrees on the prefixes.
const (
	// SettingsStream holds settings.changed.
	SettingsStream = "settings"
	// SystemStream holds system.* events.
	SystemStream = "system"
	// ClaudeIntegrationStream holds integration.claude_* events.
	ClaudeIntegrationStream = "integration:claude"
)

// SessionStream is "session:<session_id>" (claude.hook, claude.transcript_seen).
func SessionStream(sessionID string) string { return "session:" + sessionID }

// CodexStream is "codex:<root thread id>" (codex.rollout_seen). Helper
// threads' lines go to their root thread's stream.
func CodexStream(rootThreadID string) string { return "codex:" + rootThreadID }

// EntryStream is "entry:<ulid>".
func EntryStream(entryID string) string { return "entry:" + entryID }

// DayStream is "day:<YYYY-MM-DD>" (gap marks, approval, exports).
func DayStream(d model.LocalDate) string { return "day:" + d.String() }

// CalendarStream is "calendar:<source id>".
func CalendarStream(sourceID string) string { return "calendar:" + sourceID }

// RepoStream is "repo:<repo id>"; the id is the stable ID recorded at capture.
func RepoStream(repoID string) string { return "repo:" + repoID }

// CatalogStream is "catalog:<id>" for clients, projects and tasks.
func CatalogStream(id string) string { return "catalog:" + id }

// RuleStream is "rule:<id>".
func RuleStream(ruleID string) string { return "rule:" + ruleID }

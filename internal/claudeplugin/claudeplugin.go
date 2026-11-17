// Package claudeplugin manages tally's Claude Code plugin (contract C6,
// PLAN.md §11): rendering the generated local marketplace, installing and
// uninstalling it through the `claude` CLI, and reporting status. WP A
// implements [Manager]; WP D's install/uninstall and the API use it through
// this interface (tests use plugintest.NewFake).
//
// Facts from C0 (Claude Code 2.1.317) that shape the contract:
//   - Relative-path plugins in a directory marketplace load in place, so a
//     re-render takes effect at the next session start with no CLI call. If
//     the folder is missing at session start the plugin fails with
//     "cache-miss" and no hooks run: Render must never remove the live folder.
//   - "Installed" is judged by folderVersion and readFromFolder from
//     `claude plugin list --json`; version is only the last install/update.
//   - Uninstall leaves the cache directories behind.
package claudeplugin

import (
	"context"
	"errors"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// PluginID is the plugin id in Claude Code.
const PluginID = "tally@tally-local"

// MarketplaceName is the generated marketplace's name.
const MarketplaceName = "tally-local"

// Health summarises the integration.
type Health string

// Health values.
const (
	HealthOK       Health = "ok"
	HealthDegraded Health = "degraded"
	HealthBroken   Health = "broken"
)

// CLIInfo describes the claude CLI found on PATH.
type CLIInfo struct {
	Found   bool   `json:"found"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
}

// PluginErrorDetail is one item of Claude's errorDetails, e.g.
// {"type": "marketplace-load-failed", "marketplace": "tally-local"}.
type PluginErrorDetail struct {
	Type        string `json:"type"`
	Marketplace string `json:"marketplace,omitempty"`
}

// PluginInfo is tally's entry in `claude plugin list --json`.
type PluginInfo struct {
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Scope     string `json:"scope,omitempty"`
	// Version is the last installed/updated version (Claude's "version").
	Version string `json:"version,omitempty"`
	// FolderVersion is the version actually loaded (Claude's "folderVersion").
	FolderVersion string `json:"folder_version,omitempty"`
	// ReadFromFolder must equal <data>/claude-marketplace/plugins/tally.
	ReadFromFolder string              `json:"read_from_folder,omitempty"`
	Errors         []string            `json:"errors"`
	ErrorDetails   []PluginErrorDetail `json:"error_details"`
}

// LastEvent is the most recent hook event the daemon ingested.
type LastEvent struct {
	At            time.Time `json:"at"`
	PluginVersion string    `json:"plugin_version"`
	SessionID     string    `json:"session_id"`
}

// StaleSession is a live session still running an older plugin version.
type StaleSession struct {
	SessionID     string    `json:"session_id"`
	PluginVersion string    `json:"plugin_version"`
	LastSeen      time.Time `json:"last_seen"`
}

// PolicyBlocker is a managed or user setting that stops tally's hooks
// (allowManagedHooksOnly, disableAllHooks, strictPluginOnlyCustomization,
// strictKnownMarketplaces, blockedMarketplaces, enabledPlugins[id] == false).
type PolicyBlocker struct {
	Setting string `json:"setting"`
	// File is the settings file it was found in.
	File   string `json:"file"`
	Detail string `json:"detail,omitempty"`
}

// TranscriptInfo describes Claude's transcript store (PLAN.md §7.2).
type TranscriptInfo struct {
	Root              string           `json:"root"`
	CleanupPeriodDays int              `json:"cleanup_period_days"`
	OldestAvailable   *model.LocalDate `json:"oldest_available,omitempty"`
}

// Status is the model of Settings → Integrations and `tally claude status --json`
// (PLAN.md §11.4). The JSON keys are snake_case.
type Status struct {
	ClaudeCLI             CLIInfo         `json:"claude_cli"`
	MarketplaceRegistered bool            `json:"marketplace_registered"`
	Plugin                PluginInfo      `json:"plugin"`
	RenderedVersion       string          `json:"rendered_version"`
	DaemonVersion         string          `json:"daemon_version"`
	LastEvent             *LastEvent      `json:"last_event,omitempty"`
	StaleSessions         []StaleSession  `json:"stale_sessions"`
	PolicyBlockers        []PolicyBlocker `json:"policy_blockers"`
	Transcripts           TranscriptInfo  `json:"transcripts"`
	Health                Health          `json:"health" enum:"ok,degraded,broken"`
	Advice                []string        `json:"advice"`
}

// RenderResult describes a rendered marketplace.
type RenderResult struct {
	Version string
	// Path is <data>/claude-marketplace.
	Path string
	// Changed is false when the files on disk were already identical.
	Changed bool
}

// Manager is the plugin lifecycle. Every method is safe to call repeatedly.
type Manager interface {
	// Render writes the marketplace for the running binary without ever
	// removing the live plugin folder. Called on every daemon start and after
	// updates; emits integration.claude_plugin_rendered.
	Render(ctx context.Context) (RenderResult, error)
	// Install registers the marketplace and installs the plugin with the
	// claude CLI (`--scope user`). Returns [ErrCLINotFound] without the CLI.
	Install(ctx context.Context) error
	// Uninstall removes the plugin and then the marketplace.
	Uninstall(ctx context.Context) error
	// Repair re-renders, re-adds the marketplace, reinstalls and enables.
	Repair(ctx context.Context) error
	// Status gathers the three version signals, policy blockers and health.
	Status(ctx context.Context) (Status, error)
	// SetTranscriptRetention backs up ~/.claude/settings.json and sets only
	// cleanupPeriodDays (the one direct settings edit, PLAN.md §7.2); the
	// caller must have the user's explicit confirmation.
	SetTranscriptRetention(ctx context.Context, days int) error
}

// ErrCLINotFound means no claude executable was found on PATH; the UI shows
// the manual commands instead.
var ErrCLINotFound = errors.New("claudeplugin: claude CLI not found on PATH")

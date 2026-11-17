// Package doctorchecks registers the `tally doctor` checks that need the
// store, the Claude plugin manager or the calendar package (PLAN.md §10.4,
// §11.4), on top of WP D's built-in ones, through doctor.Register:
//
//   - database: schema version against this binary (a newer schema means
//     the daemon refuses to start and exits 0), pending migrations, and
//     SQLite's quick_check;
//   - settings: stored keys settings.LoadReport ignored (invalid values);
//   - ingest: the running daemon's ingester totals, quarantine count and
//     projector skip counters (GET /control/diagnostics);
//   - calendar_secrets: calendar.SecretsWarning (plaintext secrets file);
//   - claude_plugin: the plugin manager's status and advice;
//   - codex_sessions, codex_mcp: the Codex reader and tally's MCP server in
//     Codex (codex.go);
//   - background_panics: panics the daemon's background services recovered
//     from since start (GET /control/diagnostics).
//
// Every check is read-only: the database is opened with store.OpenReadOnly.
package doctorchecks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/update"
)

// PluginManager builds the Claude plugin manager the claude_plugin check
// asks for status (tests replace it). db may be nil.
var PluginManager = func(env doctor.Env, db *store.DB) (claudeplugin.Manager, error) {
	cfg := claudeplugin.Config{DataDir: env.Paths.DataDir, Version: env.Version, Exe: env.Exe}
	if db != nil {
		cfg.DB = db.ReadDB()
	}
	return claudeplugin.New(cfg)
}

var once sync.Once

// Register adds the checks to the doctor (idempotent).
func Register() {
	once.Do(func() {
		for _, c := range Checks() {
			doctor.Register(c)
		}
	})
}

// Checks returns this package's checks in display order.
func Checks() []doctor.Check {
	return []doctor.Check{
		{Name: "database", Run: checkDatabase},
		{Name: "settings", Run: checkSettings},
		{Name: "ingest", Run: checkIngest},
		{Name: "calendar_secrets", Run: checkCalendarSecrets},
		{Name: "claude_plugin", Run: checkClaudePlugin},
		{Name: "transcripts", Run: checkTranscripts},
		{Name: "codex_sessions", Run: checkCodexSessions},
		{Name: "codex_mcp", Run: checkCodexMCP},
		{Name: "git_scanner", Run: checkGitScanner},
		{Name: "background_panics", Run: checkPanics},
	}
}

// BinarySchemaVersion is the newest migration this binary embeds.
func BinarySchemaVersion() int64 {
	var v int64
	names, _ := fs.Glob(migrations.FS, "*.sql")
	for _, n := range names {
		num, _, _ := strings.Cut(n, "_")
		if x, err := strconv.ParseInt(num, 10, 64); err == nil && x > v {
			v = x
		}
	}
	return v
}

// mcpMode reads mcp.enabled from the database (unknown without one).
func mcpMode(ctx context.Context, d *store.DB) claudeplugin.MCPMode {
	if d == nil {
		return claudeplugin.MCPUnknown
	}
	s, err := settings.Load(ctx, d.ReadDB(), update.DefaultSource)
	if err != nil {
		return claudeplugin.MCPUnknown
	}
	return claudeplugin.MCPModeOf(s.MCP.Enabled)
}

func openRO(ctx context.Context, p runtime.Paths) (*store.DB, error) {
	if _, err := os.Stat(p.DB); err != nil {
		return nil, err
	}
	return store.OpenReadOnly(ctx, p.DB)
}

func checkDatabase(ctx context.Context, env doctor.Env) doctor.Result {
	d, err := openRO(ctx, env.Paths)
	if errors.Is(err, os.ErrNotExist) {
		return doctor.Result{Status: doctor.Skip, Detail: "no database yet (the daemon creates it on first start)"}
	}
	if err != nil {
		return doctor.Result{Status: doctor.Fail, Detail: err.Error()}
	}
	defer d.Close()
	var dbv int64
	if err := d.ReadDB().QueryRowContext(ctx, `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&dbv); err != nil {
		return doctor.Result{Status: doctor.Fail, Detail: "schema version: " + err.Error()}
	}
	bin := BinarySchemaVersion()
	switch {
	case dbv > bin:
		return doctor.Result{Status: doctor.Fail,
			Detail: fmt.Sprintf("schema version %d is newer than this binary's %d: the daemon will not start", dbv, bin),
			Fix:    "install the newer tally that migrated this database (or restore a backup from " + env.Paths.Backups + ")"}
	}
	var check string
	if err := d.ReadDB().QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check); err != nil {
		return doctor.Result{Status: doctor.Fail, Detail: "quick_check: " + err.Error()}
	}
	if check != "ok" {
		return doctor.Result{Status: doctor.Fail, Detail: "quick_check: " + check, Fix: "restore a backup from " + env.Paths.Backups}
	}
	if dbv < bin {
		return doctor.Result{Status: doctor.Warn, Detail: fmt.Sprintf("schema %d, binary %d: migrations pending", dbv, bin),
			Fix: "restart the daemon (it backs up, then migrates)"}
	}
	return doctor.Result{Status: doctor.OK, Detail: fmt.Sprintf("schema %d, integrity ok", dbv)}
}

func checkSettings(ctx context.Context, env doctor.Env) doctor.Result {
	d, err := openRO(ctx, env.Paths)
	if err != nil {
		return doctor.Result{Status: doctor.Skip, Detail: "no database"}
	}
	defer d.Close()
	_, ignored, err := settings.LoadReport(ctx, d.ReadDB(), update.DefaultSource)
	if err != nil {
		return doctor.Result{Status: doctor.Fail, Detail: err.Error()}
	}
	if len(ignored) > 0 {
		return doctor.Result{Status: doctor.Warn, Detail: "ignored invalid settings (defaults used): " + strings.Join(ignored, ", "),
			Fix: "set them again in Settings → Preferences"}
	}
	return doctor.Result{Status: doctor.OK, Detail: "all stored settings valid"}
}

func checkIngest(ctx context.Context, env doctor.Env) doctor.Result {
	c, err := client.Connect(env.Paths)
	if err != nil {
		return doctor.Result{Status: doctor.Skip, Detail: "daemon not running; counters unavailable"}
	}
	var dg compose.Diagnostics
	if err := c.Do(ctx, "GET", "/control/diagnostics", &dg); err != nil {
		return doctor.Result{Status: doctor.Warn, Detail: err.Error()}
	}
	parts := []string{}
	if dg.Ingester != nil {
		parts = append(parts, fmt.Sprintf("since start: %d ingested, %d duplicates, %d quarantined, %d failed",
			dg.Ingester.Ingested, dg.Ingester.Duplicates, dg.Ingester.Quarantined, dg.Ingester.Failed))
	}
	skipped := 0
	var kinds []string
	for _, s := range dg.Skipped {
		skipped += s.Count
		kinds = append(kinds, fmt.Sprintf("%s/%s=%d", s.Projector, s.Type, s.Count))
	}
	sort.Strings(kinds)
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d events skipped by projectors (%s)", skipped, strings.Join(kinds, ", ")))
	}
	detail := strings.Join(parts, "; ")
	switch {
	case dg.Quarantine > 0 || (dg.Ingester != nil && dg.Ingester.Failed > 0):
		return doctor.Result{Status: doctor.Warn, Detail: detail, Fix: "inspect " + env.Paths.SpoolQuarantine + " and logs/daemon.log"}
	case skipped > 0:
		// Expected after a rollback (events of a newer binary); worth knowing.
		return doctor.Result{Status: doctor.Warn, Detail: detail, Fix: "events from a newer tally are kept and applied after an upgrade"}
	}
	if detail == "" {
		detail = "nothing ingested since start"
	}
	return doctor.Result{Status: doctor.OK, Detail: detail}
}

func checkCalendarSecrets(_ context.Context, env doctor.Env) doctor.Result {
	if w := calendar.SecretsWarning(env.Paths.DataDir); w != "" {
		return doctor.Result{Status: doctor.Warn, Detail: w, Fix: "install a Secret Service keyring (Linux) so secrets leave the plaintext file"}
	}
	return doctor.Result{Status: doctor.OK, Detail: "no plaintext calendar secrets"}
}

func checkClaudePlugin(ctx context.Context, env doctor.Env) doctor.Result {
	d, _ := openRO(ctx, env.Paths)
	if d != nil {
		defer d.Close()
	}
	m, err := PluginManager(env, d)
	if err != nil {
		return doctor.Result{Status: doctor.Fail, Detail: err.Error()}
	}
	st, err := m.Status(ctx)
	if err != nil && !errors.Is(err, claudeplugin.ErrCLINotFound) {
		return doctor.Result{Status: doctor.Warn, Detail: err.Error()}
	}
	detail := fmt.Sprintf("health %s; rendered %s", st.Health, st.RenderedVersion)
	if st.Plugin.Installed {
		detail += fmt.Sprintf(", installed %s (loaded %s)", st.Plugin.Version, st.Plugin.FolderVersion)
	}
	if !st.ClaudeCLI.Found {
		detail += "; claude CLI not found"
	}
	// The MCP switch and whether the plugin declares the server
	// (docs/MCP-PLAN.md §3): "mcp: on, rendered: yes".
	mode, rendered := mcpMode(ctx, d), claudeplugin.MCPRendered(env.Paths.ClaudeMarketplace)
	detail += "; " + claudeplugin.MCPSummary(mode, rendered)
	advice := st.Advice
	mcpAdvice := ""
	if st.RenderedVersion != "" {
		mcpAdvice = claudeplugin.MCPAdvice(mode, rendered)
	}
	if mcpAdvice != "" {
		advice = append(slices.Clone(advice), mcpAdvice)
	}
	fix := strings.Join(advice, "; ")
	switch {
	case st.Health == claudeplugin.HealthOK && mcpAdvice == "":
		return doctor.Result{Status: doctor.OK, Detail: detail}
	case st.Health == claudeplugin.HealthOK, st.Health == claudeplugin.HealthDegraded:
		return doctor.Result{Status: doctor.Warn, Detail: detail, Fix: fix}
	}
	if fix == "" {
		fix = "run `tally claude repair`"
	}
	return doctor.Result{Status: doctor.Fail, Detail: detail, Fix: fix}
}

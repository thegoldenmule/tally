package claudeplugin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin/integrationproj"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Scope is the only install scope tally uses: user scope applies to every
// project on the machine.
const Scope = "user"

// StaleWindow bounds how far back a session counts as live for
// stale_sessions (a session with no SessionEnd for longer is presumed dead).
const StaleWindow = 7 * 24 * time.Hour

// Runner runs the claude executable with args and env and returns stdout.
// A non-zero exit is an error that should carry stderr.
type Runner func(ctx context.Context, env []string, exe string, args ...string) ([]byte, error)

// Config configures [CLIManager]. Only DataDir and Version are required.
type Config struct {
	// DataDir is the tally data directory; [New] makes it absolute.
	DataDir string
	// Version is the daemon version (rendered as the plugin version).
	Version string
	// Exe is the running tally binary (default os.Executable); HookCommand
	// picks the hook executable from it.
	Exe string
	// HookCommand overrides the hook executable written to hooks.json.
	HookCommand string
	// MCPEnabled reads the mcp.enabled setting (the daemon reads its
	// settings projection; the CLI asks a running daemon). Nil, or an
	// error, renders with [MCPUnknown]: the .mcp.json on disk is kept as it
	// is (docs/MCP-PLAN.md §3).
	MCPEnabled func(ctx context.Context) (bool, error)
	// CLI is the claude executable; empty means look it up on PATH
	// (claude.exe on Windows).
	CLI string
	// Env is the environment for claude calls (default os.Environ()). When
	// ClaudeConfigDir is set it is passed as CLAUDE_CONFIG_DIR.
	Env []string
	// ClaudeConfigDir is Claude Code's config directory (default
	// $CLAUDE_CONFIG_DIR, else ~/.claude): user settings, transcripts and
	// the plugin cache live there.
	ClaudeConfigDir string
	// ManagedSettingsDir overrides the OS managed-settings directory
	// (Appendix A.1) for policy checks.
	ManagedSettingsDir string
	// Run executes claude (default: os/exec with Timeout).
	Run Runner
	// Timeout bounds each claude call (default 60 s).
	Timeout time.Duration
	// Appender, when set, receives integration.* events (the daemon passes
	// its store; CLI commands without a daemon pass nil).
	Appender store.Appender
	// DB, when set, is a read handle on the database holding the
	// integration projection: Status then reports last_event and
	// stale_sessions, and status changes are compared with the stored
	// snapshot.
	DB db.DBTX
	// Actor is the actor of emitted events (default daemon).
	Actor events.Actor
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// CLIManager is the real [Manager]: it renders the marketplace and drives
// the claude CLI (PLAN.md §11).
type CLIManager struct {
	cfg Config

	mu   sync.Mutex // serializes mutating operations
	last *events.ClaudeStatusChangedV1
}

var _ Manager = (*CLIManager)(nil)

// New returns a manager for cfg.
func New(cfg Config) (*CLIManager, error) {
	if cfg.DataDir == "" || cfg.Version == "" {
		return nil, errors.New("claudeplugin: Config needs DataDir and Version")
	}
	abs, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("claudeplugin: data directory: %w", err)
	}
	cfg.DataDir = abs
	if cfg.Exe == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.Exe = exe
		}
	}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	cfg.Env = quietEnv(cfg.Env)
	if cfg.ClaudeConfigDir != "" {
		cfg.Env = append(slices.DeleteFunc(slices.Clone(cfg.Env), func(kv string) bool {
			return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=")
		}), "CLAUDE_CONFIG_DIR="+cfg.ClaudeConfigDir)
	} else {
		cfg.ClaudeConfigDir = defaultClaudeConfigDir(cfg.Env)
	}
	if cfg.Run == nil {
		cfg.Run = execRunner
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = time.Minute
	}
	if cfg.Actor == "" {
		cfg.Actor = events.ActorDaemon
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CLIManager{cfg: cfg}, nil
}

func defaultClaudeConfigDir(env []string) string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok && v != "" {
			return v
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// MarketplaceDir is <data>/claude-marketplace.
func (m *CLIManager) MarketplaceDir() string {
	return filepath.Join(m.cfg.DataDir, "claude-marketplace")
}

// PluginFolder is the folder Claude Code must load the plugin from
// (readFromFolder): <data>/claude-marketplace/plugins/tally.
func (m *CLIManager) PluginFolder() string {
	return filepath.Join(m.MarketplaceDir(), filepath.FromSlash(PluginDir))
}

// ClaudeConfigDir is the Claude Code config directory the manager uses.
func (m *CLIManager) ClaudeConfigDir() string { return m.cfg.ClaudeConfigDir }

func (m *CLIManager) hookCommand() string {
	if m.cfg.HookCommand != "" {
		return m.cfg.HookCommand
	}
	return HookCommand(m.cfg.DataDir, m.cfg.Exe)
}

// Render implements [Manager].
func (m *CLIManager) Render(ctx context.Context) (RenderResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.render(ctx)
}

// MCPMode reads the mcp.enabled setting through Config.MCPEnabled:
// [MCPUnknown] without one or when it fails.
func (m *CLIManager) MCPMode(ctx context.Context) MCPMode {
	if m.cfg.MCPEnabled == nil {
		return MCPUnknown
	}
	on, err := m.cfg.MCPEnabled(ctx)
	if err != nil {
		return MCPUnknown
	}
	return MCPModeOf(on)
}

// MCPRendered reports whether .mcp.json is rendered.
func (m *CLIManager) MCPRendered() bool { return MCPRendered(m.MarketplaceDir()) }

// MCPFile is the rendered .mcp.json's path (it may not exist).
func (m *CLIManager) MCPFile() string {
	return filepath.Join(m.MarketplaceDir(), filepath.FromSlash(MCPFile))
}

func (m *CLIManager) render(ctx context.Context) (RenderResult, error) {
	c := RenderConfig{DataDir: m.cfg.DataDir, Version: m.cfg.Version, Command: m.hookCommand(), MCP: m.MCPMode(ctx)}
	if c.MCP == MCPOn {
		if c.MCPCommand = MCPCommand(m.cfg.DataDir, m.cfg.Exe); c.MCPCommand == "" {
			c.MCP = MCPUnknown // only a hook-only binary to offer: keep what is there
		}
	}
	files, err := RenderFiles(c)
	if err != nil {
		return RenderResult{}, err
	}
	if c.MCP == MCPUnknown {
		if err := KeepMCP(m.MarketplaceDir(), files); err != nil {
			return RenderResult{}, err
		}
	}
	changed, err := RenderTo(m.MarketplaceDir(), files)
	if err != nil {
		return RenderResult{}, err
	}
	res := RenderResult{Version: m.cfg.Version, Path: m.MarketplaceDir(), Changed: changed}
	if changed || m.projectedRenderedVersion(ctx) != m.cfg.Version {
		if err := m.emit(ctx, events.ClaudePluginRenderedV1{Version: res.Version, Path: res.Path}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// projectedRenderedVersion is the rendered version the projection holds,
// "" without a DB, so a render is announced at least once per version.
func (m *CLIManager) projectedRenderedVersion(ctx context.Context) string {
	if m.cfg.DB == nil || m.cfg.Appender == nil {
		return m.cfg.Version // nothing to compare with: rely on Changed
	}
	row, err := db.New(m.cfg.DB).GetClaudeIntegration(ctx)
	if err != nil {
		return ""
	}
	return row.RenderedVersion
}

// Install implements [Manager].
func (m *CLIManager) Install(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cli, err := m.cli()
	if err != nil {
		return err
	}
	if _, err := m.render(ctx); err != nil {
		return err
	}
	if err := m.ensureMarketplace(ctx, cli); err != nil {
		return err
	}
	if err := m.install(ctx, cli); err != nil {
		return err
	}
	return m.ensureEnabled(ctx, cli)
}

// Uninstall implements [Manager]. It removes the plugin, then the
// marketplace, then tally's plugin cache under the Claude config directory
// (the CLI leaves it behind, C0). The rendered folder stays in the data dir.
func (m *CLIManager) Uninstall(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cli, err := m.cli()
	if err != nil {
		return err
	}
	var errs []error
	plugins, err := m.plugins(ctx, cli)
	if err != nil {
		return err
	}
	if _, ok := findPlugin(plugins); ok {
		if _, err := m.run(ctx, cli, "plugin", "uninstall", PluginID, "-s", Scope, "-y", "--json"); err != nil {
			errs = append(errs, err)
		}
	}
	mkts, err := m.marketplaces(ctx, cli)
	if err != nil {
		errs = append(errs, err)
	} else if _, ok := findMarketplace(mkts); ok {
		if _, err := m.run(ctx, cli, "plugin", "marketplace", "remove", MarketplaceName, "--scope", Scope); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if m.cfg.ClaudeConfigDir != "" {
		_ = os.RemoveAll(filepath.Join(m.cfg.ClaudeConfigDir, "plugins", "cache", MarketplaceName))
	}
	return m.emit(ctx, events.ClaudePluginUninstalledV1{})
}

// Repair implements [Manager]: re-render, make sure the marketplace points
// at the data dir, reinstall when the plugin is missing or failed to load,
// refresh the recorded version after an update, and enable it.
func (m *CLIManager) Repair(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cli, err := m.cli()
	if err != nil {
		return err
	}
	if _, err := m.render(ctx); err != nil {
		return err
	}
	if err := m.ensureMarketplace(ctx, cli); err != nil {
		return err
	}
	plugins, err := m.plugins(ctx, cli)
	if err != nil {
		return err
	}
	p, ok := findPlugin(plugins)
	switch {
	case !ok:
		if err := m.install(ctx, cli); err != nil {
			return err
		}
	case len(p.Errors) > 0 || len(p.ErrorDetails) > 0 || !samePath(p.ReadFromFolder, m.PluginFolder()):
		if _, err := m.run(ctx, cli, "plugin", "uninstall", PluginID, "-s", Scope, "-y", "--json"); err != nil {
			return err
		}
		if err := m.install(ctx, cli); err != nil {
			return err
		}
	case p.Version != m.cfg.Version:
		// Load-in-place already runs the new version; update only refreshes
		// what `plugin list` reports as "version".
		if _, err := m.run(ctx, cli, "plugin", "update", PluginID, "-s", Scope, "-y", "--json"); err != nil {
			return err
		}
	}
	return m.ensureEnabled(ctx, cli)
}

func (m *CLIManager) ensureMarketplace(ctx context.Context, cli string) error {
	mkts, err := m.marketplaces(ctx, cli)
	if err != nil {
		return err
	}
	if mk, ok := findMarketplace(mkts); ok {
		if samePath(mk.Path, m.MarketplaceDir()) || samePath(mk.InstallLocation, m.MarketplaceDir()) {
			return nil
		}
		if _, err := m.run(ctx, cli, "plugin", "marketplace", "remove", MarketplaceName, "--scope", Scope); err != nil {
			return err
		}
	}
	_, err = m.run(ctx, cli, "plugin", "marketplace", "add", m.MarketplaceDir(), "--scope", Scope)
	return err
}

// install installs the plugin, or updates it when an older version is
// already installed (`plugin install` is a no-op then), and records the
// version the CLI reports afterwards.
func (m *CLIManager) install(ctx context.Context, cli string) error {
	plugins, err := m.plugins(ctx, cli)
	if err != nil {
		return err
	}
	switch p, ok := findPlugin(plugins); {
	case !ok:
		if _, err := m.run(ctx, cli, "plugin", "install", PluginID, "--scope", Scope, "-y", "--json"); err != nil {
			return err
		}
	case p.Version != m.cfg.Version:
		if _, err := m.run(ctx, cli, "plugin", "update", PluginID, "-s", Scope, "-y", "--json"); err != nil {
			return err
		}
	}
	plugins, err = m.plugins(ctx, cli)
	if err != nil {
		return err
	}
	p, ok := findPlugin(plugins)
	if !ok {
		return fmt.Errorf("claudeplugin: %s is not listed after install", PluginID)
	}
	version := p.Version
	if version == "" {
		version = p.FolderVersion
	}
	return m.emit(ctx, events.ClaudePluginInstalledV1{Version: version, Scope: Scope, CLIVersion: m.cliVersion(ctx, cli)})
}

func (m *CLIManager) ensureEnabled(ctx context.Context, cli string) error {
	plugins, err := m.plugins(ctx, cli)
	if err != nil {
		return err
	}
	p, ok := findPlugin(plugins)
	if !ok {
		return fmt.Errorf("claudeplugin: %s is not listed after install", PluginID)
	}
	if !p.Enabled {
		if _, err := m.run(ctx, cli, "plugin", "enable", PluginID, "-s", Scope); err != nil {
			return err
		}
	}
	return nil
}

// Status implements [Manager]. CLI failures do not fail it: they lower the
// health and add advice. It emits integration.claude_status_changed when
// the compact snapshot differs from the last one.
func (m *CLIManager) Status(ctx context.Context) (Status, error) {
	s := Status{
		DaemonVersion:  m.cfg.Version,
		Plugin:         PluginInfo{Errors: []string{}, ErrorDetails: []PluginErrorDetail{}},
		StaleSessions:  []StaleSession{},
		PolicyBlockers: []PolicyBlocker{},
		Advice:         []string{},
	}
	s.RenderedVersion = renderedVersion(m.MarketplaceDir())
	var probs probe
	if cli, err := m.cli(); err == nil {
		s.ClaudeCLI = CLIInfo{Found: true, Path: cli, Version: m.cliVersion(ctx, cli)}
		if mkts, err := m.marketplaces(ctx, cli); err != nil {
			probs.cliErrors = append(probs.cliErrors, err.Error())
		} else if mk, ok := findMarketplace(mkts); ok {
			s.MarketplaceRegistered = true
			probs.marketplaceElsewhere = !samePath(mk.Path, m.MarketplaceDir()) && !samePath(mk.InstallLocation, m.MarketplaceDir())
		}
		if plugins, err := m.plugins(ctx, cli); err != nil {
			probs.cliErrors = append(probs.cliErrors, err.Error())
		} else if p, ok := findPlugin(plugins); ok {
			s.Plugin = p.info()
		}
	}
	s.PolicyBlockers = CheckPolicy(m.cfg.ClaudeConfigDir, m.managedSettingsDir(), m.MarketplaceDir())
	s.Transcripts = Transcripts(m.cfg.ClaudeConfigDir)
	if err := m.observed(ctx, &s); err != nil {
		probs.cliErrors = append(probs.cliErrors, err.Error())
	}
	s.Health, s.Advice = assess(s, m.PluginFolder(), probs)
	if err := m.emitStatus(ctx, s); err != nil {
		return s, err
	}
	return s, nil
}

// observed fills last_event and stale_sessions from the projection.
func (m *CLIManager) observed(ctx context.Context, s *Status) error {
	if m.cfg.DB == nil {
		return nil
	}
	q := db.New(m.cfg.DB)
	latest, err := q.LatestClaudePluginSession(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("claudeplugin: read sessions: %w", err)
	}
	s.LastEvent = &LastEvent{At: integrationproj.ParseTime(latest.LastSeen), PluginVersion: latest.PluginVersion, SessionID: latest.SessionID}
	current := s.RenderedVersion
	if current == "" {
		current = m.cfg.Version
	}
	stale, err := q.StaleClaudeSessions(ctx, db.StaleClaudeSessionsParams{
		CurrentVersion: current, Since: integrationproj.FormatTime(m.cfg.Now().Add(-StaleWindow)),
	})
	if err != nil {
		return fmt.Errorf("claudeplugin: read stale sessions: %w", err)
	}
	for _, r := range stale {
		s.StaleSessions = append(s.StaleSessions, StaleSession{SessionID: r.SessionID, PluginVersion: r.PluginVersion, LastSeen: integrationproj.ParseTime(r.LastSeen)})
	}
	return nil
}

// probe carries Status findings that are not fields of [Status].
type probe struct {
	marketplaceElsewhere bool
	cliErrors            []string
}

// ManualInstallCommands are the commands the user runs to install when
// tally cannot find the claude CLI (PLAN.md §11.2 fallback).
func ManualInstallCommands(marketplaceDir string) []string {
	return []string{
		fmt.Sprintf("claude plugin marketplace add %q --scope %s", marketplaceDir, Scope),
		fmt.Sprintf("claude plugin install %s --scope %s", PluginID, Scope),
	}
}

// ManualRepairCommands re-add the marketplace, reinstall and enable.
func ManualRepairCommands(marketplaceDir string) []string {
	return []string{
		fmt.Sprintf("claude plugin marketplace remove %s --scope %s", MarketplaceName, Scope),
		fmt.Sprintf("claude plugin marketplace add %q --scope %s", marketplaceDir, Scope),
		fmt.Sprintf("claude plugin install %s --scope %s", PluginID, Scope),
		fmt.Sprintf("claude plugin enable %s -s %s", PluginID, Scope),
	}
}

// ManualUninstallCommands remove the plugin, then the marketplace.
func ManualUninstallCommands() []string {
	return []string{
		fmt.Sprintf("claude plugin uninstall %s -s %s", PluginID, Scope),
		fmt.Sprintf("claude plugin marketplace remove %s --scope %s", MarketplaceName, Scope),
	}
}

// assess derives health and advice from a status (PLAN.md §11.3, §11.4):
// broken when hooks cannot run (no rendered folder, not installed, disabled,
// blocked by policy, failed to load), degraded when they run but something
// is off (load errors, a version or folder mismatch, stale sessions, no CLI
// to verify), ok otherwise.
func assess(s Status, pluginFolder string, p probe) (Health, []string) {
	var broken, degraded bool
	advice := []string{}
	add := func(b *bool, msg string) { *b = true; advice = append(advice, msg) }

	if s.RenderedVersion == "" {
		add(&broken, "The plugin folder is missing: run `tally claude repair` (the daemon also re-renders it at start).")
	} else if s.RenderedVersion != s.DaemonVersion {
		add(&degraded, fmt.Sprintf("The rendered plugin is %s but the daemon is %s: run `tally claude repair`.", s.RenderedVersion, s.DaemonVersion))
	}
	if !s.ClaudeCLI.Found {
		msg := "The claude CLI was not found on PATH, so the install cannot be checked. Install Claude Code, or run: " +
			strings.Join(ManualInstallCommands(filepath.Dir(filepath.Dir(pluginFolder))), " && ")
		if s.LastEvent == nil {
			add(&broken, msg)
		} else {
			add(&degraded, msg)
		}
	} else {
		for _, e := range p.cliErrors {
			add(&degraded, "A claude CLI call failed: "+e)
		}
		switch {
		case !s.MarketplaceRegistered && !s.Plugin.Installed:
			add(&broken, "The plugin is not installed: run `tally claude install`.")
		case !s.MarketplaceRegistered:
			add(&broken, "The tally-local marketplace is not registered: run `tally claude repair`.")
		case !s.Plugin.Installed:
			add(&broken, "The plugin is not installed: run `tally claude install`.")
		}
		if p.marketplaceElsewhere {
			add(&degraded, "The tally-local marketplace points at another folder: run `tally claude repair`.")
		}
		if s.Plugin.Installed {
			if !s.Plugin.Enabled {
				add(&broken, "The plugin is disabled in Claude Code: run `tally claude repair` to enable it.")
			}
			if len(s.Plugin.Errors) > 0 || len(s.Plugin.ErrorDetails) > 0 {
				if s.Plugin.ReadFromFolder == "" {
					add(&broken, "Claude Code failed to load the plugin ("+strings.Join(s.Plugin.Errors, "; ")+"): run `tally claude repair`.")
				} else {
					add(&degraded, "Claude Code reported plugin errors: "+strings.Join(s.Plugin.Errors, "; "))
				}
			} else if s.Plugin.ReadFromFolder != "" && !samePath(s.Plugin.ReadFromFolder, pluginFolder) {
				add(&degraded, "Claude Code loads the plugin from "+s.Plugin.ReadFromFolder+" instead of "+pluginFolder+": run `tally claude repair`.")
			}
			if s.Plugin.FolderVersion != "" && s.Plugin.FolderVersion != s.DaemonVersion {
				add(&degraded, fmt.Sprintf("Claude Code loads plugin %s but the daemon is %s; new sessions pick up the re-rendered plugin.", s.Plugin.FolderVersion, s.DaemonVersion))
			}
		}
	}
	for _, b := range s.PolicyBlockers {
		add(&broken, fmt.Sprintf("Policy %s in %s stops tally's hooks. %s", b.Setting, b.File, b.Detail))
	}
	if n := len(s.StaleSessions); n > 0 {
		add(&degraded, fmt.Sprintf("%d running Claude session(s) still use an older plugin; they switch at their next start.", n))
	}
	switch {
	case broken:
		return HealthBroken, advice
	case degraded:
		return HealthDegraded, advice
	}
	return HealthOK, advice
}

// Snapshot is the compact form of s recorded by
// integration.claude_status_changed.
func Snapshot(s Status) events.ClaudeStatusChangedV1 {
	blockers := make([]string, 0, len(s.PolicyBlockers))
	for _, b := range s.PolicyBlockers {
		blockers = append(blockers, b.Setting)
	}
	return events.ClaudeStatusChangedV1{
		Health: string(s.Health), CLIFound: s.ClaudeCLI.Found, CLIVersion: s.ClaudeCLI.Version,
		Installed: s.Plugin.Installed, Enabled: s.Plugin.Enabled, FolderVersion: s.Plugin.FolderVersion,
		RenderedVersion: s.RenderedVersion, Errors: slices.Clone(s.Plugin.Errors), PolicyBlockers: blockers,
	}
}

func sameSnapshot(a, b events.ClaudeStatusChangedV1) bool {
	norm := func(v []string) []string {
		if len(v) == 0 {
			return nil
		}
		return v
	}
	a.Errors, b.Errors = norm(a.Errors), norm(b.Errors)
	a.PolicyBlockers, b.PolicyBlockers = norm(a.PolicyBlockers), norm(b.PolicyBlockers)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// emitStatus appends integration.claude_status_changed when the snapshot
// differs from the stored one (projection) or the last one emitted.
func (m *CLIManager) emitStatus(ctx context.Context, s Status) error {
	if m.cfg.Appender == nil {
		return nil
	}
	snap := Snapshot(s)
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.last
	if m.cfg.DB != nil {
		if row, err := db.New(m.cfg.DB).GetClaudeIntegration(ctx); err == nil && row.Health != "" {
			p := events.ClaudeStatusChangedV1{
				Health: row.Health, CLIFound: row.CliFound == 1, CLIVersion: row.CliVersion,
				Installed: row.Installed == 1, Enabled: row.Enabled == 1, FolderVersion: row.FolderVersion,
				RenderedVersion: row.StatusRenderedVersion,
			}
			_ = json.Unmarshal([]byte(row.ErrorsJson), &p.Errors)
			_ = json.Unmarshal([]byte(row.PolicyBlockersJson), &p.PolicyBlockers)
			prev = &p
		}
	}
	if prev != nil && sameSnapshot(*prev, snap) {
		return nil
	}
	if err := m.emit(ctx, snap); err != nil {
		return err
	}
	m.last = &snap
	return nil
}

// emit appends one integration event when an Appender is configured.
func (m *CLIManager) emit(ctx context.Context, data any) error {
	if m.cfg.Appender == nil {
		return nil
	}
	d, err := events.NewDraft(events.ClaudeIntegrationStream, data, events.Meta{
		Source: events.SourceSystem, Actor: m.cfg.Actor, OccurredAt: m.cfg.Now().UTC(),
	})
	if err != nil {
		return err
	}
	_, err = m.cfg.Appender.Append(ctx, []events.Draft{d})
	return err
}

// cli returns the claude executable or [ErrCLINotFound].
func (m *CLIManager) cli() (string, error) {
	if m.cfg.CLI != "" {
		if _, err := os.Stat(m.cfg.CLI); err != nil {
			return "", ErrCLINotFound
		}
		return m.cfg.CLI, nil
	}
	if p := lookCLI(); p != "" {
		return p, nil
	}
	return "", ErrCLINotFound
}

// quietVars are set on every claude call the daemon makes: status, version
// and plugin commands need no network, and without them each call can
// reach Anthropic (telemetry, error reporting, the auto-updater): about
// three requests per daemon start, Integrations view, doctor run and
// 30-minute status tick (privacy finding P-H1).
var quietVars = []string{
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"DISABLE_TELEMETRY=1",
	"DISABLE_ERROR_REPORTING=1",
	"DISABLE_AUTOUPDATER=1",
}

// quietEnv returns env with [quietVars] set, replacing any value the
// daemon's own environment had for them.
func quietEnv(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		for _, q := range quietVars {
			if qk, _, _ := strings.Cut(q, "="); strings.EqualFold(k, qk) {
				return true
			}
		}
		return false
	})
	return append(out, quietVars...)
}

// versionKey identifies one claude binary: a new install or auto-update
// changes its size or mtime.
type versionKey struct {
	path  string
	size  int64
	mtime time.Time
}

var (
	versionMu    sync.Mutex
	versionCache = map[versionKey]string{}
)

// resetVersionCache empties the `claude --version` cache (tests).
func resetVersionCache() {
	versionMu.Lock()
	versionCache = map[versionKey]string{}
	versionMu.Unlock()
}

// cliVersion returns the version `claude --version` prints, cached per
// binary (path, size, mtime), so status checks do not spawn claude for it
// every time. A failed run is not cached.
func (m *CLIManager) cliVersion(ctx context.Context, cli string) string {
	var key versionKey
	fi, statErr := os.Stat(cli)
	if statErr == nil {
		key = versionKey{path: cli, size: fi.Size(), mtime: fi.ModTime()}
		versionMu.Lock()
		v, ok := versionCache[key]
		versionMu.Unlock()
		if ok {
			return v
		}
	}
	out, err := m.run(ctx, cli, "--version")
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return ""
	}
	if statErr == nil {
		versionMu.Lock()
		if len(versionCache) > 16 {
			clear(versionCache)
		}
		versionCache[key] = f[0]
		versionMu.Unlock()
	}
	return f[0]
}

func (m *CLIManager) run(ctx context.Context, cli string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()
	out, err := m.cfg.Run(ctx, m.cfg.Env, cli, args...)
	if err != nil {
		return out, fmt.Errorf("claudeplugin: claude %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// execRunner is the default [Runner].
func execRunner(ctx context.Context, env []string, exe string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return stdout.Bytes(), fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}

// listEntry is one item of `claude plugin list --json` (C0 shape).
type listEntry struct {
	ID             string              `json:"id"`
	Version        string              `json:"version"`
	Scope          string              `json:"scope"`
	Enabled        bool                `json:"enabled"`
	InstallPath    string              `json:"installPath"`
	ReadFromFolder string              `json:"readFromFolder"`
	FolderVersion  string              `json:"folderVersion"`
	Errors         []string            `json:"errors"`
	ErrorDetails   []PluginErrorDetail `json:"errorDetails"`
}

func (e listEntry) info() PluginInfo {
	p := PluginInfo{
		Installed: true, Enabled: e.Enabled, Scope: e.Scope, Version: e.Version,
		FolderVersion: e.FolderVersion, ReadFromFolder: e.ReadFromFolder,
		Errors: e.Errors, ErrorDetails: e.ErrorDetails,
	}
	if p.Errors == nil {
		p.Errors = []string{}
	}
	if p.ErrorDetails == nil {
		p.ErrorDetails = []PluginErrorDetail{}
	}
	return p
}

// marketplaceEntry is one item of `claude plugin marketplace list --json`.
type marketplaceEntry struct {
	Name            string `json:"name"`
	Source          string `json:"source"`
	Path            string `json:"path"`
	InstallLocation string `json:"installLocation"`
}

func (m *CLIManager) plugins(ctx context.Context, cli string) ([]listEntry, error) {
	out, err := m.run(ctx, cli, "plugin", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []listEntry
	if err := decodeJSONOutput(out, &list); err != nil {
		return nil, fmt.Errorf("claudeplugin: plugin list --json: %w", err)
	}
	return list, nil
}

func (m *CLIManager) marketplaces(ctx context.Context, cli string) ([]marketplaceEntry, error) {
	out, err := m.run(ctx, cli, "plugin", "marketplace", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []marketplaceEntry
	if err := decodeJSONOutput(out, &list); err != nil {
		return nil, fmt.Errorf("claudeplugin: plugin marketplace list --json: %w", err)
	}
	return list, nil
}

// decodeJSONOutput decodes the first JSON value in out, skipping any
// banner text the CLI may print before it.
func decodeJSONOutput(out []byte, v any) error {
	if t := bytes.TrimSpace(out); bytes.HasSuffix(t, []byte("null")) && !bytes.ContainsAny(t, "[{") {
		return nil
	}
	i := bytes.IndexAny(out, "[{")
	if i < 0 {
		return errors.New("no JSON in output")
	}
	return json.NewDecoder(bytes.NewReader(out[i:])).Decode(v)
}

func findPlugin(list []listEntry) (listEntry, bool) {
	for _, e := range list {
		if e.ID == PluginID && (e.Scope == "" || e.Scope == Scope) {
			return e, true
		}
	}
	return listEntry{}, false
}

func findMarketplace(list []marketplaceEntry) (marketplaceEntry, bool) {
	for _, e := range list {
		if e.Name == MarketplaceName {
			return e, true
		}
	}
	return marketplaceEntry{}, false
}

// samePath compares two paths after cleaning and resolving symlinks
// (macOS /var vs /private/var), case-insensitively on Windows.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	norm := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return p
	}
	a, b = norm(a), norm(b)
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// renderedVersion reads the version of the rendered plugin.json, "" when
// it is missing.
func renderedVersion(marketplaceDir string) string {
	b, err := os.ReadFile(filepath.Join(marketplaceDir, filepath.FromSlash(PluginManifestFile)))
	if err != nil {
		return ""
	}
	var p struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Version
}

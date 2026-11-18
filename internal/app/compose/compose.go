// Package compose is the daemon's composition root (PLAN.md §2, §15.3
// Phase 3 step 3). [Options.Wire] is installed as app.DaemonOptions.Compose;
// app.RunDaemon calls it once it holds daemon.lock and auth.token exists:
//
//  1. the update step (update.Startup): resolve a staged switch, resume or
//     run a rollback, count this start of a new binary; a rollback that
//     must restart the daemon returns exit code 75;
//  2. the downgrade guard (update.CheckSchema): a database migrated by a
//     newer binary returns store.ErrSchemaNewer unchanged (the CLI logs it
//     and exits 0, doctor reports it);
//  3. open the store with every projector from the shared list
//     (internal/app/projectors): pre-migrate backup when migrations are
//     pending, migrate, sync the projections; start the SSE [Bridge] (the
//     store's OnAppend) and append system.daemon_started;
//  4. render the Claude plugin (claudeplugin.Manager.Render), with
//     .mcp.json following the mcp.enabled setting; a settings.changed for
//     that key re-renders it (docs/MCP-PLAN.md §3);
//  5. build the services (spool ingester, calendar poller, transcript
//     backfill, git scanner, sleep detector, daily backup, blob retention,
//     Claude plugin status, the update service) and the API dependencies
//     (day model, live view, SSE hub; calendars and repos).
//
// app.RunDaemon then starts the services and the HTTP server and writes
// daemon.json. The update service writes update-ok once a new binary has
// run healthily for update.HealthyAfter (update.WatchHealth in its loop).
// Shutdown runs in reverse under one 10 s deadline: HTTP, services, then
// Wiring.Close (bridge, store), then the lock.
package compose

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/api/sources"
	"github.com/thegoldenmule/tally/internal/api/sources/calsvc"
	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/codexcli"
	catcmd "github.com/thegoldenmule/tally/internal/commands/catalog"
	daycmd "github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/sleep"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/sources/codex"
	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/update"
)

// Options configure the composition root.
type Options struct {
	// Exe is the tally binary the plugin's hooks run when <data>/bin/tally
	// does not exist: the path as invoked, made absolute, symlinks kept
	// (default [InvokedExe]). claudeplugin.HookCommand prefers
	// <data>/bin/tally[.exe] whenever it exists.
	Exe string
	// UpdateSource is the build's default update.source for the settings
	// defaults (default "off"). WP G sets it from the build's DefaultSource.
	UpdateSource string
	// Plugin replaces the Claude plugin manager (tests). Nil builds
	// claudeplugin.New with the store as Appender and DB.
	Plugin claudeplugin.Manager
	// ClaudeConfigDir and ClaudeCLI are passed to claudeplugin.Config
	// (tests point them at scratch locations); empty means the defaults.
	ClaudeConfigDir string
	ClaudeCLI       string
	// IsolateClaude (tests) keeps the default plugin manager and the
	// transcript backfill away from the developer's real Claude setup:
	// unless ClaudeConfigDir or $CLAUDE_CONFIG_DIR names one, the config
	// directory (and so the fallback transcript root) is
	// <data>/claude-config-test, and unless ClaudeCLI is set, the CLI is a
	// path that does not exist. It isolates the Codex reader the same way:
	// unless the codex.home setting names one, the Codex home is
	// <data>/codex-home-test, never $CODEX_HOME or ~/.codex, and the codex
	// CLI behind Settings → Integrations is a path that does not exist.
	IsolateClaude bool
	// SkipServices builds no background services (tests that drive the
	// ingester themselves). The store, projections and API are still wired.
	SkipServices bool
	// Now is the clock (default time.Now).
	Now func() time.Time
	// OnWired, when set, receives the wired components (tests).
	OnWired func(*Daemon)
	// UpdateKeys replace the trusted release keys (tests; nil means
	// update.TrustedPublicKeys).
	UpdateKeys []minisign.PublicKey
	// HealthyAfter overrides update.HealthyAfter (tests).
	HealthyAfter time.Duration
	// Commit and BuildDate are the binary's build metadata (Settings → System).
	Commit, BuildDate string
	// Doctor runs `tally doctor`'s checks for GET /api/system/doctor. The
	// checks live in internal/app/doctorchecks, which imports this package,
	// so cmd/daemon.go supplies it. Nil leaves the endpoint a 501.
	Doctor func(ctx context.Context, p runtime.Paths, version string) (system.DoctorReport, error)
}

// Daemon holds the wired components, for tests and diagnostics.
type Daemon struct {
	Store    *store.DB
	Hub      *live.Hub
	Builder  *daymodel.Builder
	Bridge   *Bridge
	Plugin   claudeplugin.Manager
	Ingester *claude.Ingester
	Poller   *calendar.Poller
	Backfill *claude.Backfill
	Codex    *codex.Reader
	Scanner  *gitsrc.Scanner
	Updates  *update.Service
}

// InvokedExe returns the running binary as invoked (os.Args[0]), made
// absolute and looked up on PATH when it has no directory, without
// resolving symlinks: a Homebrew symlink must stay a symlink, or the hooks
// would pin a Cellar path that `brew upgrade` deletes. It falls back to
// os.Executable.
func InvokedExe() string {
	if len(os.Args) > 0 && os.Args[0] != "" {
		a := os.Args[0]
		if filepath.Base(a) == a {
			if p, err := exec.LookPath(a); err == nil {
				a = p
			}
		}
		if abs, err := filepath.Abs(a); err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() {
				return abs
			}
		}
	}
	exe, _ := os.Executable()
	return exe
}

// Wire builds the daemon for env (see the package documentation).
func (o Options) Wire(ctx context.Context, env app.ComposeEnv) (w *app.Wiring, err error) {
	log := env.Logger
	if log == nil {
		log = slog.Default()
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	source := o.UpdateSource
	if source == "" {
		source = update.DefaultSource
	}
	p := env.Paths

	// Update step (PLAN.md §12.3, G.md §9): resolve a staged switch, resume
	// or run a rollback, count this start. Never run on while a rollback is
	// unfinished: exit 75 and let the next start resume it.
	up, uerr := update.Startup(ctx, update.StartupOptions{Paths: p, CurrentVersion: env.Version, Now: now})
	if up.Decision == update.Restart {
		log.Warn("update: restart after startup step", "err", uerr)
		return nil, &app.ExitCodeError{Code: update.ExitRestart, Err: uerr}
	}
	if uerr != nil {
		log.Warn("update: startup step", "err", uerr)
	}
	// Downgrade guard: a schema newer than this binary means a newer tally
	// migrated the database; it names the backup to restore.
	if err := update.CheckSchema(ctx, p.DB, p.Backups, migrations.FS); err != nil {
		if errors.Is(err, store.ErrSchemaNewer) {
			log.Error("database schema is newer than this binary; not starting (exit 0)", "err", err)
			return nil, err
		}
		return nil, fmt.Errorf("check schema: %w", err)
	}

	hub := live.NewHub(0)
	builder := &daymodel.Builder{UpdateSource: source, Now: now}
	bridge := &Bridge{Hub: hub, Builder: builder, Logger: log, Now: now}

	reg, err := projectors.Registry()
	if err != nil {
		return nil, err
	}
	// The git scanner (built below, after the store) watches committed
	// hook events for Claude Stops.
	var scanner atomic.Pointer[gitsrc.Scanner]
	// A change of mcp.enabled re-renders the plugin (.mcp.json comes or
	// goes, docs/MCP-PLAN.md §3). The manager is built below; until then a
	// request is a no-op, and the start render covers it.
	mcpRR := newMCPRerender()
	var pluginRef atomic.Pointer[claudeplugin.Manager]
	onAppend := func(envs []events.Envelope) {
		bridge.OnAppend(envs)
		if s := scanner.Load(); s != nil {
			s.Observe(envs)
		}
		mcpRR.Observe(envs)
	}
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, BackupDir: p.Backups, OnAppend: onAppend, Logger: log})
	if err != nil {
		if errors.Is(err, store.ErrSchemaNewer) {
			return nil, err
		}
		return nil, fmt.Errorf("open store: %w", err)
	}
	if err := repos.RecordWorktrees(ctx, d.ReadDB(), d); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("record linked worktrees: %w", err)
	}
	bctx, stopBridge := context.WithCancel(context.Background())
	bridgeDone := make(chan struct{})
	closeAll := func(cctx context.Context) error {
		stopBridge()
		for _, done := range []chan struct{}{bridgeDone, mcpRR.done} {
			select {
			case <-done:
			case <-cctx.Done():
			}
		}
		return d.Close()
	}
	defer func() {
		if err != nil {
			_ = closeAll(context.Background())
		}
	}()
	builder.DB, bridge.DB = d.ReadDB(), d.ReadDB()
	go func() {
		defer close(bridgeDone)
		bridge.Run(bctx)
	}()
	go mcpRR.Run(bctx, log, func(ctx context.Context) error {
		pm := pluginRef.Load()
		if pm == nil {
			return nil
		}
		defer lockPlugin(ctx, p.DataDir, log)()
		if ctx.Err() != nil {
			return nil // shutting down while waiting for the lock
		}
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		res, err := (*pm).Render(rctx)
		if err == nil {
			log.Info("claude plugin re-rendered after an MCP setting change", "changed", res.Changed)
		}
		return err
	})
	if mig := d.Migration(); mig.From != mig.To {
		log.Info("schema migrated", "from", mig.From, "to", mig.To, "backup", mig.Backup)
		// store.Open appended system.migrated and system.backup_created.
		if mig.Backup != "" {
			if err := update.RecordPreMigrateBackup(p.UpdateState, mig.Backup); err != nil {
				log.Warn("update: record pre-migrate backup", "err", err)
			}
		}
	}

	meta := events.Meta{OccurredAt: now().UTC(), Source: events.SourceSystem, Actor: events.ActorDaemon}
	started := []events.Draft{}
	if up.Updated != nil {
		started = append(started, mustDraft(events.SystemStream, *up.Updated, meta))
	}
	started = append(started, mustDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: env.Version}, meta))
	if _, err := d.Append(ctx, started); err != nil {
		return nil, fmt.Errorf("append system.daemon_started: %w", err)
	}
	if e2eAfterStarted != nil {
		e2eAfterStarted(env.Version)
	}

	s, err := builder.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}

	// IsolateClaude (tests): the plugin manager and the transcript backfill
	// never touch the developer's real Claude config or transcripts.
	cfgDir, cli := o.ClaudeConfigDir, o.ClaudeCLI
	if o.IsolateClaude {
		if cfgDir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
			cfgDir = filepath.Join(p.DataDir, "claude-config-test")
		}
		if cli == "" {
			cli = filepath.Join(p.DataDir, "no-claude-cli-in-tests")
		}
	}
	plugin := o.Plugin
	if plugin == nil {
		exe := o.Exe
		if exe == "" {
			exe = InvokedExe()
		}
		m, err := claudeplugin.New(claudeplugin.Config{DataDir: p.DataDir, Version: env.Version, Exe: exe,
			ClaudeConfigDir: cfgDir, CLI: cli, Appender: d, DB: d.ReadDB(), Now: now,
			// .mcp.json follows the setting (docs/MCP-PLAN.md §3).
			MCPEnabled: func(ctx context.Context) (bool, error) {
				s, err := builder.Settings(ctx)
				return s.MCP.Enabled, err
			}})
		if err != nil {
			return nil, fmt.Errorf("claude plugin: %w", err)
		}
		plugin = m
	}
	pluginRef.Store(&plugin)
	// Render on every start, so a new daemon version (self-update, manual
	// copy) is what the next Claude session loads (PLAN.md §11.1). A render
	// failure degrades the integration; it does not stop the daemon.
	if res, err := plugin.Render(ctx); err != nil {
		log.Warn("render claude plugin", "err", err)
	} else {
		log.Info("claude plugin rendered", "version", res.Version, "changed", res.Changed)
	}

	settingsNow := func(ctx context.Context) model.Settings {
		cur, err := builder.Settings(ctx)
		if err != nil {
			log.Warn("settings", "err", err)
			return model.DefaultSettings(source)
		}
		return cur
	}
	bg := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 5*time.Second)
	}

	dm := &Daemon{Store: d, Hub: hub, Builder: builder, Bridge: bridge, Plugin: plugin}
	dm.Updates = update.NewService(update.ServiceOptions{
		Paths: p, Version: env.Version, Logger: log, Now: now, Keys: o.UpdateKeys, HealthyAfter: cmp.Or(o.HealthyAfter, e2eHealthyAfter),
		Settings: func() model.UpdateSettings { c, cancel := bg(); defer cancel(); return settingsNow(c).Update },
		Healthy:  func(ctx context.Context) error { return d.ReadDB().PingContext(ctx) },
		OnStatus: func(st apitypes.UpdateStatus) { _ = hub.Publish(0, st) },
		// Apply and rollback end in a restart: shut down, then OnRestart.
		Restart: func(context.Context) error { env.Restart(); return nil },
	})
	identityEmails := func() []string { c, cancel := bg(); defer cancel(); return settingsNow(c).Identity.Emails }
	zone := func() *time.Location {
		c, cancel := bg()
		defer cancel()
		if loc, err := daymodel.Zone(settingsNow(c)); err == nil {
			return loc
		}
		return time.Local
	}
	secrets := calendar.NewSecretStore(p.DataDir)
	// The Codex home the reader reads: codex.home, else $CODEX_HOME or
	// ~/.codex; under IsolateClaude a scratch folder in the data dir.
	codexHome := func(ctx context.Context) string {
		home := settingsNow(ctx).Codex.Home
		if home == "" && o.IsolateClaude {
			return filepath.Join(p.DataDir, "codex-home-test")
		}
		return codex.DefaultHome(home)
	}
	services := app.NewRegistry()
	if !o.SkipServices {
		dm.Ingester = claude.New(claude.Options{Store: d, Spool: p.Spool, Logger: log,
			// A session's own CLAUDE_CONFIG_DIR makes its projects dir a
			// transcript root (PLAN.md §7.2; dm.Backfill is set below).
			OnConfigDir: func(dir string) {
				if dm.Backfill != nil {
					dm.Backfill.AllowConfigDir(dir)
				}
			},
			StoreText: func(ctx context.Context) bool { return settingsNow(ctx).PromptRetentionDays != 0 }})
		dm.Poller = calendar.NewPoller(calendar.Config{
			Appender: d, Repo: calendar.NewRepo(d.ReadDB()), SyncState: calendar.NewSyncStateStore(d.WriteDB()),
			Secrets: secrets, Logger: log, Now: now,
			Emails:   identityEmails,
			Interval: func() time.Duration { c, cancel := bg(); defer cancel(); return settingsNow(c).CalendarPoll.Std() },
			Location: zone,
		})
		// WP K: transcript backfill (roots learned from the hooks'
		// transcript_path, else <Claude config>/projects) and the git
		// scanner (every git_scan and after a Claude Stop).
		dm.Backfill = claude.NewBackfill(claude.BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), Logger: log, Now: now,
			FallbackRoots: func() []string { return []string{claude.DefaultTranscriptRoot(cfgDir)} },
			// Learned roots must lie in Claude Code's projects directory:
			// the daemon's (CLAUDE_CONFIG_DIR) or the default ~/.claude one.
			AllowedRoots: func() []string { return claude.AllowedTranscriptRoots(cfgDir) }})
		// Codex session files (docs/CODEX-PLAN.md §3.1): codex.enabled,
		// codex.home, and text under prompt_retention_days like the hooks.
		dm.Codex = codex.New(codex.Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Logger: log, Now: now,
			Enabled:       func(ctx context.Context) bool { return settingsNow(ctx).Codex.Enabled },
			Home:          codexHome,
			RetentionDays: func(ctx context.Context) int { return settingsNow(ctx).PromptRetentionDays }})
		dm.Scanner = gitsrc.New(gitsrc.Options{Appender: d, Read: d.ReadDB(), Logger: log, Now: now, Emails: identityEmails,
			Interval: func() time.Duration { c, cancel := bg(); defer cancel(); return settingsNow(c).GitScan.Std() }})
		scanner.Store(dm.Scanner)
		for _, svc := range []app.Service{
			dm.Ingester,
			dm.Poller,
			dm.Backfill,
			dm.Codex,
			dm.Scanner,
			&sleep.Detector{Appender: d, Logger: log},
			&store.BackupService{DB: d, Dir: p.Backups, Logger: log,
				Keep: func(ctx context.Context) int { return settingsNow(ctx).Backups.DailyKeep }},
			&store.RetentionService{Blobs: d, Logger: log,
				Days: func(ctx context.Context) int { return settingsNow(ctx).PromptRetentionDays }},
			&claudeplugin.StatusService{Manager: plugin},
			dm.Updates,
		} {
			if err := services.Add(svc); err != nil {
				return nil, err
			}
		}
	}
	if o.OnWired != nil {
		o.OnWired(dm)
	}
	cals := &calsvc.Service{Manager: &calendar.Manager{Appender: d, Secrets: secrets}, Repo: calendar.NewRepo(d.ReadDB()),
		Emails: identityEmails, Location: zone, Now: now}
	if dm.Poller != nil {
		cals.Poller = dm.Poller
	}

	// The Codex panel in Settings → Integrations (docs/CODEX-PLAN.md §3.7). Under
	// IsolateClaude the codex CLI is a path that does not exist, so tests
	// never find or run the developer's codex.
	// codex calls get CODEX_HOME = the home the reader reads, so Register
	// writes the MCP entry into the Codex config whose sessions tally reads
	// (tally commands and the doctor resolve the same home from the stored
	// setting: codexsvc.HomeFor), and add/remove hold codex-mcp.lock
	// against `tally codex mcp on|off`.
	codexCfg := codexcli.Config{Home: codexHome}
	if o.IsolateClaude {
		codexCfg.CLI = filepath.Join(p.DataDir, "no-codex-cli-in-tests")
	}
	codexSvc := &codexsvc.Service{CLI: codexsvc.NewClient(p, codexCfg), DataDir: p.DataDir, Home: codexHome,
		Enabled: func(ctx context.Context) bool { return settingsNow(ctx).Codex.Enabled },
		Exe:     func() string { return cmp.Or(o.Exe, InvokedExe()) }}
	if dm.Codex != nil {
		codexSvc.Reader = dm.Codex
	}

	var doctorFn func(context.Context) (system.DoctorReport, error)
	if o.Doctor != nil {
		doctorFn = func(ctx context.Context) (system.DoctorReport, error) { return o.Doctor(ctx, p, env.Version) }
	}

	return &app.Wiring{
		Services: services,
		Deps: api.Deps{
			Days: days.Deps{Model: builder, Commands: &daycmd.Service{Store: d, Read: d.ReadDB(), UpdateSource: source, Now: now}},
			Catalog: catalog.Deps{Service: &catcmd.Service{Store: d, DB: d.ReadDB(), Builder: builder,
				ExportDir: filepath.Join(p.DataDir, "exports"), Now: now}},
			Live: live.Deps{Hub: hub, Live: func(ctx context.Context) (model.LiveModel, error) { return builder.Live(ctx, d) }},
			System: system.Deps{
				Updates: updates{dm.Updates}, Plugin: plugin, Codex: codexSvc, Store: d, Settings: builder.Settings, UpdateSource: source, Paths: p,
				Build:     system.Build{Version: env.Version, Commit: o.Commit, Date: o.BuildDate},
				StartedAt: now().UTC(), Now: now, Doctor: doctorFn,
			},
			Sources: sources.Deps{Calendars: cals, Read: d.ReadDB(), Appender: d, Now: now},
		},
		PreferredPort: s.Server.PreferredPort,
		// update-ok after 30 s of health is written by the update service
		// (update.WatchHealth in its loop).
		OnRestart:   restartStrategy(p, log),
		Close:       closeAll,
		Diagnostics: dm.diagnostics,
	}, nil
}

// Hooks set only in binaries built with the tally_e2e tag (e2e.go).
var (
	e2eHealthyAfter    time.Duration
	e2eTakeoverTimeout time.Duration
	e2eAfterStarted    func(version string)
)

func mustDraft(stream string, data any, m events.Meta) events.Draft {
	d, err := events.NewDraft(stream, data, m)
	if err != nil {
		panic(err) // a registered payload type; cannot fail
	}
	return d
}

// Diagnostics is GET /control/diagnostics: in-process counters `tally
// doctor` cannot read from the database.
type Diagnostics struct {
	Ingester   *claude.Stats `json:"ingester,omitempty"`
	Quarantine int           `json:"quarantine"`
	// Skipped are events a projector skipped since start (unknown versions,
	// undecodable data; unknown types under projector "*").
	Skipped   []Skip                 `json:"skipped"`
	Migration store.MigrationResult  `json:"migration"`
	Sync      projections.SyncReport `json:"projection_sync"`
	// Backfill counts transcript lines read, unknown lines included (WP K).
	Backfill *claude.BackfillStats `json:"backfill,omitempty"`
	// Codex is the Codex session-file reader's counters (CODEX-PLAN.md §3.6).
	Codex *codex.Stats `json:"codex,omitempty"`
	// Git is the git scanner's per-repo state, with skip reasons (WP K).
	Git *gitsrc.Report `json:"git,omitempty"`
	// Panics are the panics recovered in background services since start
	// (internal/app/safego): type and time only, never the value.
	Panics []safego.Stat `json:"panics"`
}

// Skip is one projections skip counter.
type Skip struct {
	Projector string `json:"projector"`
	Type      string `json:"type"`
	Count     int    `json:"count"`
}

func (dm *Daemon) diagnostics(context.Context) any {
	out := Diagnostics{Skipped: []Skip{}, Migration: dm.Store.Migration(), Sync: dm.Store.ProjectionSync(), Panics: safego.Stats()}
	if dm.Ingester != nil {
		t := dm.Ingester.Totals()
		out.Ingester = &t
		out.Quarantine, _ = dm.Ingester.QuarantineCount()
	}
	if dm.Backfill != nil {
		b := dm.Backfill.Totals()
		out.Backfill = &b
	}
	if dm.Codex != nil {
		c := dm.Codex.Totals()
		out.Codex = &c
	}
	if dm.Scanner != nil {
		r := dm.Scanner.Report()
		out.Git = &r
	}
	for k, n := range dm.Store.Skipped() {
		out.Skipped = append(out.Skipped, Skip{Projector: k.Projector, Type: k.Type, Count: n})
	}
	return out
}

// restartStrategy is what the daemon does after an update was applied or a
// rollback requested (G.md §9): under launchd or systemd (TALLY_SUPERVISOR)
// exit 75 and let the service manager start the new binary; otherwise hand
// over with update.Takeover (release the lock, spawn bin/tally daemon
// --takeover, wait for update-ok). A takeover that failed but took the lock
// back keeps this process running: compose and serve again (Startup then
// sees what the takeover left: a rollback done or requested).
func restartStrategy(p runtime.Paths, log *slog.Logger) func(ctx context.Context, lc app.LockControl) (bool, error) {
	return func(ctx context.Context, lc app.LockControl) (bool, error) {
		if update.Supervised() {
			log.Info("update: exiting for the service manager to restart", "code", update.ExitRestart)
			return false, &app.ExitCodeError{Code: update.ExitRestart}
		}
		// Takeover's default Env is runtime.DaemonEnv: the new daemon keeps
		// CLAUDE_CONFIG_DIR (only hooks strip it).
		err := update.Takeover(ctx, update.TakeoverOptions{Paths: p, ReleaseLock: lc.Release, ReacquireLock: lc.Reacquire, Timeout: e2eTakeoverTimeout})
		var te *update.TakeoverError
		switch {
		case err == nil:
			log.Info("update: the new daemon took over")
			return false, nil
		case errors.As(err, &te) && te.Relocked:
			log.Warn("update: takeover failed; continuing", "err", err, "rolled_back", te.RolledBack, "deferred", te.Deferred)
			return true, nil
		}
		log.Error("update: takeover failed", "err", err)
		return false, err
	}
}

// updates adapts update.Service to the API's system.Updater: a disabled
// source is not an error, and busy, nothing-to-apply, no-previous and an
// expired rollback window are system.ErrUpdateConflict (409).
type updates struct{ s *update.Service }

func (u updates) Status() apitypes.UpdateStatus { return u.s.Status() }

func (u updates) Check(ctx context.Context) (apitypes.UpdateStatus, error) {
	return mapUpdateErr(u.s.Check(ctx))
}

func (u updates) Apply(ctx context.Context) (apitypes.UpdateStatus, error) {
	return mapUpdateErr(u.s.Apply(ctx))
}

func (u updates) Rollback(ctx context.Context) (apitypes.UpdateStatus, error) {
	return mapUpdateErr(u.s.Rollback(ctx))
}

func mapUpdateErr(st apitypes.UpdateStatus, err error) (apitypes.UpdateStatus, error) {
	switch {
	case err == nil, errors.Is(err, update.ErrDisabled):
		return st, nil
	case errors.Is(err, update.ErrBusy), errors.Is(err, update.ErrNoPrevious), errors.Is(err, update.ErrRollbackExpired), errors.Is(err, update.ErrNoUpdate):
		return st, fmt.Errorf("%w: %w", system.ErrUpdateConflict, err)
	}
	return st, err
}

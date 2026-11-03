// Package compose is the daemon's composition root (PLAN.md §2, §15.3
// Phase 3 step 3). [Options.Wire] is installed as app.DaemonOptions.Compose;
// app.RunDaemon calls it once it holds daemon.lock and auth.token exists:
//
//  1. open the store: pre-migrate backup when migrations are pending, then
//     migrate; store.ErrSchemaNewer is returned unchanged (the CLI logs it
//     and exits 0, doctor reports it);
//  2. [WP G hook point] check update-state.json (update.Startup);
//  3. register every projector from the shared list (internal/app/projectors);
//  4. render the Claude plugin (claudeplugin.Manager.Render);
//  5. build the services (spool ingester, calendar poller, sleep detector,
//     daily backup, blob retention, Claude plugin status; [WP G hook point]
//     the update checker) and the API dependencies (H0: day model, live
//     view, SSE hub fed by the store's OnAppend through [Bridge]).
//
// app.RunDaemon then starts the services and the HTTP server and writes
// daemon.json; Wiring.Ready is the [WP G hook point] for marking update-ok
// after 30 s of health. Shutdown runs in reverse under one 10 s deadline:
// HTTP, services, then Wiring.Close (bridge, store), then the lock.
package compose

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"tally/internal/api"
	"tally/internal/api/days"
	"tally/internal/api/live"
	"tally/internal/app"
	"tally/internal/app/daymodel"
	"tally/internal/app/projectors"
	"tally/internal/claudeplugin"
	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections"
	"tally/internal/runtime/sleep"
	"tally/internal/sources/calendar"
	"tally/internal/sources/claude"
	"tally/internal/store"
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
	// SkipServices builds no background services (tests that drive the
	// ingester themselves). The store, projections and API are still wired.
	SkipServices bool
	// Now is the clock (default time.Now).
	Now func() time.Time
	// OnWired, when set, receives the wired components (tests).
	OnWired func(*Daemon)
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
		source = model.UpdateSourceOff
	}
	p := env.Paths

	hub := live.NewHub(0)
	builder := &daymodel.Builder{UpdateSource: source, Now: now}
	bridge := &Bridge{Hub: hub, Builder: builder, Logger: log, Now: now}

	reg, err := projectors.Registry()
	if err != nil {
		return nil, err
	}
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, BackupDir: p.Backups, OnAppend: bridge.OnAppend, Logger: log})
	if err != nil {
		if errors.Is(err, store.ErrSchemaNewer) {
			return nil, err
		}
		return nil, fmt.Errorf("open store: %w", err)
	}
	bctx, stopBridge := context.WithCancel(context.Background())
	bridgeDone := make(chan struct{})
	closeAll := func(cctx context.Context) error {
		stopBridge()
		select {
		case <-bridgeDone:
		case <-cctx.Done():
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
	if mig := d.Migration(); mig.From != mig.To {
		log.Info("schema migrated", "from", mig.From, "to", mig.To, "backup", mig.Backup)
	}

	// [WP G hook point] update-state.json: update.Startup counts this start
	// attempt and decides on a rollback before anything else runs. Wire it
	// here once internal/update is merged (PLAN.md §12.3).

	if _, err := d.Append(ctx, []events.Draft{mustDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: env.Version},
		events.Meta{OccurredAt: now().UTC(), Source: events.SourceSystem, Actor: events.ActorDaemon})}); err != nil {
		return nil, fmt.Errorf("append system.daemon_started: %w", err)
	}

	s, err := builder.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}

	plugin := o.Plugin
	if plugin == nil {
		exe := o.Exe
		if exe == "" {
			exe = InvokedExe()
		}
		cfgDir, cli := o.ClaudeConfigDir, o.ClaudeCLI
		if testing.Testing() && cfgDir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
			// A daemon inside `go test` never reads the developer's real
			// Claude config or runs their claude CLI.
			cfgDir = filepath.Join(p.DataDir, "claude-config-test")
			if cli == "" {
				cli = filepath.Join(p.DataDir, "no-claude-cli-in-tests")
			}
		}
		m, err := claudeplugin.New(claudeplugin.Config{DataDir: p.DataDir, Version: env.Version, Exe: exe,
			ClaudeConfigDir: cfgDir, CLI: cli, Appender: d, DB: d.ReadDB(), Now: now})
		if err != nil {
			return nil, fmt.Errorf("claude plugin: %w", err)
		}
		plugin = m
	}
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
	services := app.NewRegistry()
	if !o.SkipServices {
		dm.Ingester = claude.New(claude.Options{Store: d, Spool: p.Spool, Logger: log,
			StoreText: func(ctx context.Context) bool { return settingsNow(ctx).PromptRetentionDays != 0 }})
		dm.Poller = calendar.NewPoller(calendar.Config{
			Appender: d, Repo: calendar.NewRepo(d.ReadDB()), SyncState: calendar.NewSyncStateStore(d.WriteDB()),
			Secrets: calendar.NewSecretStore(p.DataDir), Logger: log, Now: now,
			Emails:   func() []string { c, cancel := bg(); defer cancel(); return settingsNow(c).Identity.Emails },
			Interval: func() time.Duration { c, cancel := bg(); defer cancel(); return settingsNow(c).CalendarPoll.Std() },
			Location: func() *time.Location {
				c, cancel := bg()
				defer cancel()
				if loc, err := daymodel.Zone(settingsNow(c)); err == nil {
					return loc
				}
				return time.Local
			},
		})
		for _, svc := range []app.Service{
			dm.Ingester,
			dm.Poller,
			&sleep.Detector{Appender: d, Logger: log},
			&store.BackupService{DB: d, Dir: p.Backups, Logger: log,
				Keep: func(ctx context.Context) int { return settingsNow(ctx).Backups.DailyKeep }},
			&store.RetentionService{Blobs: d, Logger: log,
				Days: func(ctx context.Context) int { return settingsNow(ctx).PromptRetentionDays }},
			&claudeplugin.StatusService{Manager: plugin},
			// [WP G hook point] the update checker (update.Service) joins here.
		} {
			if err := services.Add(svc); err != nil {
				return nil, err
			}
		}
	}
	if o.OnWired != nil {
		o.OnWired(dm)
	}

	return &app.Wiring{
		Services: services,
		Deps: api.Deps{
			Days: days.Deps{Model: builder},
			Live: live.Deps{Hub: hub, Live: func(ctx context.Context) (model.LiveModel, error) { return builder.Live(ctx, d) }},
		},
		PreferredPort: s.Server.PreferredPort,
		// [WP G hook point] Ready: mark update-ok after 30 s of health
		// (update.WatchHealth) and finish a takeover (PLAN.md §12.3).
		Ready:       nil,
		Close:       closeAll,
		Diagnostics: dm.diagnostics,
	}, nil
}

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
}

// Skip is one projections skip counter.
type Skip struct {
	Projector string `json:"projector"`
	Type      string `json:"type"`
	Count     int    `json:"count"`
}

func (dm *Daemon) diagnostics(context.Context) any {
	out := Diagnostics{Skipped: []Skip{}, Migration: dm.Store.Migration(), Sync: dm.Store.ProjectionSync()}
	if dm.Ingester != nil {
		t := dm.Ingester.Totals()
		out.Ingester = &t
		out.Quarantine, _ = dm.Ingester.QuarantineCount()
	}
	for k, n := range dm.Store.Skipped() {
		out.Skipped = append(out.Skipped, Skip{Projector: k.Projector, Type: k.Type, Count: n})
	}
	return out
}

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	// The daemon interprets time zones (day boundaries, calendars); embed the
	// zone database so Windows machines without one still work.
	_ "time/tzdata"

	"github.com/thegoldenmule/tally/internal/api/server"
	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/app/doctorchecks"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/runtime/install"
	"github.com/thegoldenmule/tally/internal/store"
)

var (
	daemonPort     int
	daemonDev      bool
	daemonVitePort int
	daemonDataDir  string
	daemonTakeover int
)

// takeoverLockWait is how long `tally daemon --takeover` retries the lock
// while the old daemon lets go of it (G.md §9).
const takeoverLockWait = 10 * time.Second

// daemonCmd runs the long-lived daemon in the foreground; service managers
// and the hook's lazy spawn run exactly this.
var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run the tally daemon in the foreground",
	Long: "Run the tally daemon in the foreground on 127.0.0.1 (what launchd, systemd and the\n" +
		"hook's lazy start run). If another daemon already holds the data directory's lock,\n" +
		"it prints a message and exits 0, which service managers treat as \"do not restart\".",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(daemonDataDir)
		if err != nil {
			return err
		}
		port, err := flagOrEnvInt(cmd, "port", daemonPort, "TALLY_PORT")
		if err != nil {
			return err
		}
		vite, err := flagOrEnvInt(cmd, "vite-port", daemonVitePort, "VITE_PORT")
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(contextOf(cmd), os.Interrupt, syscall.SIGTERM)
		defer stop()
		// --port and TALLY_PORT win; otherwise settings server.preferred_port.
		fromSettings := !cmd.Flags().Changed("port") && os.Getenv("TALLY_PORT") == ""
		var lockWait time.Duration
		if daemonTakeover > 0 {
			lockWait = takeoverLockWait
		}
		err = app.RunDaemon(ctx, app.DaemonOptions{
			Paths: p, Version: rootCmd.Version, Port: port, PortFromSettings: fromSettings,
			Dev: daemonDev, VitePort: vite, Out: cmd.OutOrStdout(), LockWait: lockWait,
			Compose: compose.Options{Commit: buildCommit, BuildDate: buildDate, Doctor: daemonDoctor}.Wire,
		})
		var exit *app.ExitCodeError
		switch {
		case errors.As(err, &exit):
			// After an update or rollback under launchd/systemd: exit 75 so
			// the service manager starts the (new or restored) binary.
			if exit.Err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "tally:", exit.Err)
			}
			os.Exit(exit.Code)
		case errors.Is(err, app.ErrAlreadyRunning):
			return nil // exit 0: "do not restart" (PLAN.md §10.2)
		case errors.Is(err, store.ErrSchemaNewer):
			// A newer tally migrated this database (a rollback or a manual
			// downgrade). Exit 0 so the service manager does not restart us in
			// a loop; `tally doctor` reports it.
			fmt.Fprintf(cmd.OutOrStdout(), "tally: %v; install a newer tally (run `tally doctor`)\n", err)
			return nil
		}
		return err
	},
}

func init() {
	rootCmd.AddCommand(daemonCmd)
	daemonCmd.Flags().IntVar(&daemonPort, "port", runtime.DefaultPort, "preferred port on 127.0.0.1 (env TALLY_PORT); a random port is used only if it is in use")
	daemonCmd.Flags().BoolVar(&daemonDev, "dev", false, "development mode: trust the Vite dev server origin http://localhost:<vite-port>")
	daemonCmd.Flags().IntVar(&daemonVitePort, "vite-port", server.DefaultVitePort, "Vite dev server port for --dev (env VITE_PORT)")
	daemonCmd.Flags().IntVar(&daemonTakeover, "takeover", 0, "internal (self-update): take over from the daemon with this pid; retry the lock for 10 s")
	_ = daemonCmd.Flags().MarkHidden("takeover")
	addDataDirFlag(daemonCmd, &daemonDataDir)
}

// --- helpers shared by the runtime commands (start, stop, status, open, …) ---

// addDataDirFlag adds --data-dir (overrides TALLY_DATA_DIR and the default).
func addDataDirFlag(c *cobra.Command, p *string) {
	c.Flags().StringVar(p, "data-dir", "", "data directory (env "+runtime.EnvDataDir+"; default: the per-user data directory)")
}

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// resolvePaths returns the data layout for a --data-dir value.
func resolvePaths(flag string) (runtime.Paths, error) {
	dir, err := runtime.ResolveDataDir(flag)
	if err != nil {
		return runtime.Paths{}, err
	}
	return runtime.NewPaths(dir, exeSuffix()), nil
}

// flagOrEnvInt returns the flag if set, else the env variable if set, else
// the flag default.
func flagOrEnvInt(cmd *cobra.Command, flag string, val int, env string) (int, error) {
	if cmd.Flags().Changed(flag) {
		return val, nil
	}
	if s := os.Getenv(env); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 65535 {
			return 0, fmt.Errorf("invalid %s %q", env, s)
		}
		return n, nil
	}
	return val, nil
}

func contextOf(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// daemonDoctor runs the doctor's checks inside the daemon for the System
// page (GET /api/system/doctor).
func daemonDoctor(ctx context.Context, p runtime.Paths, version string) (system.DoctorReport, error) {
	_, all := autostartManagers()
	env := doctor.Env{Paths: p, Version: version, Exe: currentExe(), GOOS: goruntime.GOOS,
		LookPath: exec.LookPath, Autostart: all, Now: time.Now}
	doctorchecks.Register()
	r := doctor.Run(ctx, env, doctor.Checks())
	out := system.DoctorReport{GeneratedAt: r.GeneratedAt, Version: r.Version, OK: r.OK, Results: make([]system.DoctorResult, len(r.Results))}
	for i, c := range r.Results {
		out.Results[i] = system.DoctorResult{Name: c.Name, Status: string(c.Status), Detail: c.Detail, Fix: c.Fix}
	}
	return out, nil
}

// currentExe is the running binary with symlinks resolved.
func currentExe() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		return r
	}
	return exe
}

// warnNotInstalled prints a warning when this CLI is not the installed
// binary (PLAN.md §10.3: the downloaded copy never self-updates).
func warnNotInstalled(w io.Writer, p runtime.Paths) {
	if _, err := os.Stat(p.Bin); err != nil {
		return // not installed at all; nothing better to point to
	}
	if !install.RunningFromInstall(p, currentExe()) {
		fmt.Fprintf(w, "warning: running %s, not the installed %s (which self-updates)\n", currentExe(), p.Bin)
	}
}

// autostartManagers returns the managers for this OS, or nil when the real
// session environment is unavailable.
func autostartManagers() (autostart.Manager, []autostart.Manager) {
	env, err := autostart.DefaultEnv()
	if err != nil {
		return nil, nil
	}
	m, err := autostart.For(env)
	if err != nil {
		return nil, autostart.All(env)
	}
	return m, autostart.All(env)
}

// spawnDaemon starts an unsupervised daemon; tests replace it.
var spawnDaemon = install.SpawnDaemon

// startDaemon starts the daemon of p if it is not running and returns its
// URL: through the service manager when a supervised registration exists,
// otherwise detached from the installed binary (or this one).
func startDaemon(ctx context.Context, p runtime.Paths) (string, error) {
	if install.IsRunning(p) {
		return install.WaitReady(ctx, p)
	}
	started := false
	if m, _ := autostartManagers(); m != nil && m.Supervised() {
		if ok, _ := m.Installed(); ok && m.Start() == nil {
			started = true
		}
	}
	if !started {
		exe := p.Bin
		if _, err := os.Stat(exe); err != nil {
			exe = currentExe()
		}
		if err := runtime.EnsureDirs(p); err != nil {
			return "", err
		}
		if err := spawnDaemon(p, exe); err != nil {
			return "", err
		}
	}
	return install.WaitReady(ctx, p)
}

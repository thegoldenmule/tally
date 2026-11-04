package runtime

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"time"
)

// ServiceName names the autostart registration: the systemd user unit
// (tally.service), the Windows Run value and the XDG autostart entry.
const ServiceName = "tally"

// LaunchdLabel is the launchd job label and plist file name on macOS.
const LaunchdLabel = "io.github.thegoldenmule.tally"

// LaunchAgentPath is the per-user launchd plist (where kardianos/service
// writes it with UserService: true).
func LaunchAgentPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdLabel+".plist")
}

// SystemdUserUnitPath is the systemd user unit (where kardianos/service
// writes it with UserService: true: $HOME/.config/systemd/user).
func SystemdUserUnitPath(home string) string {
	return filepath.Join(home, ".config", "systemd", "user", ServiceName+".service")
}

// DaemonArgs are the arguments that run the daemon for a data directory;
// autostart registrations and [EnsureDaemon] use the same ones.
func DaemonArgs(dataDir string) []string {
	return []string{"daemon", "--data-dir", dataDir}
}

// serviceRequestTimeout bounds a launchctl/systemctl call from the hook.
const serviceRequestTimeout = time.Second

// ensurer is EnsureDaemon with its environment injected, for tests.
type ensurer struct {
	goos    string
	home    func() (string, error)
	uid     func() int
	run     func(ctx context.Context, name string, args ...string) error
	exe     func() (string, error)
	spawn   func(SpawnOptions) (int, error)
	environ func() []string
	read    func(Paths) (DaemonInfo, error)
	// probe reports whether something accepts connections on the port.
	probe func(port int) bool
}

// probeTimeout bounds the hook's connect check of a running daemon.
const probeTimeout = 300 * time.Millisecond

func tcpProbe(port int) bool {
	c, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), probeTimeout)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func defaultEnsurer() ensurer {
	return ensurer{
		goos: goruntime.GOOS,
		home: os.UserHomeDir,
		uid:  os.Getuid,
		run: func(ctx context.Context, name string, args ...string) error {
			// Output is discarded: the hook must never write to stdout or stderr.
			return exec.CommandContext(ctx, name, args...).Run()
		},
		exe: func() (string, error) {
			p, err := os.Executable()
			if err != nil {
				return "", err
			}
			if r, err := filepath.EvalSymlinks(p); err == nil {
				p = r
			}
			return p, nil
		},
		spawn:   SpawnDetached,
		environ: os.Environ,
		read:    ReadDaemonInfo,
		probe:   tcpProbe,
	}
}

// ensure starts the daemon unless daemon.json names a live process with the
// recorded identity that also accepts connections on its port. A pid that is
// alive but refuses connections (a reused pid without a recorded identity,
// or a daemon that is shutting down) counts as no daemon: an extra spawn is
// harmless, because a second daemon finds the lock held and exits 0.
func (e ensurer) ensure(p Paths) error {
	info, err := e.read(p)
	if err == nil && e.probe(info.Port) {
		return nil
	}
	if err != nil && !errors.Is(err, ErrNoDaemon) {
		return err
	}
	if e.askServiceManager() {
		return nil
	}
	exe, err := e.exe()
	if err != nil {
		return err
	}
	_, err = e.spawn(SpawnOptions{Exe: exe, Args: DaemonArgs(p.DataDir), Dir: p.DataDir, Env: DaemonEnv(e.environ())})
	return err
}

// askServiceManager starts the installed autostart service and reports
// whether the service manager accepted the request.
func (e ensurer) askServiceManager() bool {
	home, err := e.home()
	if err != nil || home == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceRequestTimeout)
	defer cancel()
	switch e.goos {
	case "darwin":
		if !exists(LaunchAgentPath(home)) {
			return false
		}
		return e.run(ctx, "launchctl", "kickstart", "gui/"+strconv.Itoa(e.uid())+"/"+LaunchdLabel) == nil
	case "linux":
		if !exists(SystemdUserUnitPath(home)) {
			return false
		}
		return e.run(ctx, "systemctl", "--user", "start", "--no-block", ServiceName+".service") == nil
	}
	return false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

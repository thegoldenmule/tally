//go:build darwin || linux

package autostart

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"
	"testing"

	"github.com/kardianos/service"

	"github.com/thegoldenmule/tally/internal/runtime"
)

// noProgram satisfies service.Interface; tally never calls service.Run (the
// daemon is a plain foreground process under the service manager).
type noProgram struct{}

func (noProgram) Start(service.Service) error { return nil }
func (noProgram) Stop(service.Service) error  { return nil }

// kardianosConfig is the service configuration both managers share.
func kardianosConfig(name string, spec Spec, opts service.KeyValue) *service.Config {
	opts["UserService"] = true
	return &service.Config{
		Name:             name,
		DisplayName:      "tally",
		Description:      "tally local time tracker daemon",
		Executable:       spec.Exe,
		Arguments:        spec.Args(),
		WorkingDirectory: spec.DataDir,
		Option:           opts,
	}
}

func pickSystem(name string) (service.System, error) {
	for _, s := range service.AvailableSystems() {
		if s.String() == name {
			return s, nil
		}
	}
	return nil, fmt.Errorf("autostart: kardianos/service has no %s system", name)
}

// live builds a service for a real side effect (install, uninstall, start).
// Inside `go test` it refuses ([ErrInTest]), so no test can ever register
// real autostart.
func live(build func(Spec) (service.Service, error), spec Spec) (service.Service, error) {
	if testing.Testing() {
		return nil, ErrInTest
	}
	return build(spec)
}

// --- launchd (macOS) ---

type launchdManager struct{ env Env }

func newLaunchd(env Env) Manager { return &launchdManager{env: env} }

func (m *launchdManager) Kind() Kind               { return KindLaunchd }
func (m *launchdManager) Location() string         { return runtime.LaunchAgentPath(m.env.Home) }
func (m *launchdManager) Supervised() bool         { return true }
func (m *launchdManager) Installed() (bool, error) { return fileExists(m.Location()) }

// launchdService builds the kardianos service. The plist is passed whole as
// the LaunchdConfig template (it contains no template actions).
func launchdService(spec Spec) (service.Service, error) {
	plist, err := RenderLaunchdPlist(spec)
	if err != nil {
		return nil, err
	}
	sys, err := pickSystem("darwin-launchd")
	if err != nil {
		return nil, err
	}
	return sys.New(noProgram{}, kardianosConfig(runtime.LaunchdLabel, spec, service.KeyValue{
		"LaunchdConfig": plist, "RunAtLoad": true, "KeepAlive": true,
	}))
}

// checkHome refuses to act when env.Home is not the account's home:
// kardianos writes the plist under user.Current().HomeDir, ignoring $HOME,
// so a mismatch (for example a test's temp HOME) would touch the real one.
func (m *launchdManager) checkHome() error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	if u.HomeDir != m.env.Home {
		return fmt.Errorf("autostart: home %q is not the account home %q; refusing to touch launchd", m.env.Home, u.HomeDir)
	}
	return nil
}

func (m *launchdManager) Install(spec Spec) ([]string, error) {
	if err := m.checkHome(); err != nil {
		return nil, err
	}
	s, err := live(launchdService, spec)
	if err != nil {
		return nil, err
	}
	if ok, _ := m.Installed(); ok {
		_ = s.Uninstall() // kardianos refuses to overwrite; this unloads and removes
	}
	if err := s.Install(); err != nil {
		return nil, err
	}
	return nil, nil
}

func (m *launchdManager) Uninstall() error {
	if ok, err := m.Installed(); err != nil || !ok {
		return err
	}
	if err := m.checkHome(); err != nil {
		return err
	}
	// The spec only shapes the file content; Uninstall needs the label.
	s, err := live(launchdService, Spec{Exe: "/unused", DataDir: "/unused"})
	if err != nil {
		return err
	}
	if err := s.Uninstall(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Start loads the agent (RunAtLoad starts it); if it is already loaded,
// it kickstarts the job instead.
func (m *launchdManager) Start() error {
	if err := m.checkHome(); err != nil {
		return err
	}
	s, err := live(launchdService, Spec{Exe: "/unused", DataDir: "/unused"})
	if err != nil {
		return err
	}
	loadErr := s.Start()
	if loadErr == nil {
		return nil
	}
	if m.env.Output != nil {
		if _, err := m.env.Output("launchctl", "kickstart", "gui/"+strconv.Itoa(os.Getuid())+"/"+runtime.LaunchdLabel); err == nil {
			return nil
		}
	}
	return loadErr
}

// --- systemd user unit (Linux) ---

type systemdManager struct{ env Env }

func newSystemd(env Env) Manager { return &systemdManager{env: env} }

func (m *systemdManager) Kind() Kind               { return KindSystemd }
func (m *systemdManager) Location() string         { return runtime.SystemdUserUnitPath(m.env.Home) }
func (m *systemdManager) Supervised() bool         { return true }
func (m *systemdManager) Installed() (bool, error) { return fileExists(m.Location()) }

func systemdService(spec Spec) (service.Service, error) {
	unit, err := RenderSystemdUnit(spec)
	if err != nil {
		return nil, err
	}
	sys, err := pickSystem("linux-systemd")
	if err != nil {
		return nil, err
	}
	return sys.New(noProgram{}, kardianosConfig(runtime.ServiceName, spec, service.KeyValue{"SystemdScript": unit}))
}

// Install writes the unit, enables it and reloads systemd (kardianos), then
// warns if lingering is off.
func (m *systemdManager) Install(spec Spec) ([]string, error) {
	s, err := live(systemdService, spec)
	if err != nil {
		return nil, err
	}
	if ok, _ := m.Installed(); ok {
		_ = s.Stop()
		_ = s.Uninstall()
	}
	if err := s.Install(); err != nil {
		return nil, err
	}
	return m.lingerNotes(), nil
}

func (m *systemdManager) lingerNotes() []string {
	if m.env.Output == nil {
		return nil
	}
	u, err := user.Current()
	if err != nil {
		return nil
	}
	out, err := m.env.Output("loginctl", "show-user", u.Username, "--property=Linger", "--value")
	if err == nil && strings.TrimSpace(out) == "yes" {
		return nil
	}
	return []string{"systemd stops user services when you log out. To keep tally running, run: loginctl enable-linger " + u.Username}
}

func (m *systemdManager) Uninstall() error {
	if ok, err := m.Installed(); err != nil || !ok {
		return err
	}
	s, err := live(systemdService, Spec{Exe: "/unused", DataDir: "/unused"})
	if err != nil {
		return err
	}
	_ = s.Stop()
	if err := s.Uninstall(); err != nil {
		// disable can fail without a user manager; remove the file anyway.
		if rmErr := os.Remove(m.Location()); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return errors.Join(err, rmErr)
		}
	}
	return nil
}

func (m *systemdManager) Start() error {
	s, err := live(systemdService, Spec{Exe: "/unused", DataDir: "/unused"})
	if err != nil {
		return err
	}
	return s.Start()
}

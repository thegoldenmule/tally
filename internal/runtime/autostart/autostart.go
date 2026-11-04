// Package autostart registers the daemon to start at login (PLAN.md §10.3):
//
//   - macOS: a launchd user agent (~/Library/LaunchAgents/<label>.plist)
//     through kardianos/service with UserService and our own plist passed
//     as the LaunchdConfig option. KeepAlive = {SuccessfulExit = false}:
//     exit 0 (lock held elsewhere, clean stop) is not restarted; exit 75
//     (after an update) and crashes are.
//   - Linux with a systemd user manager: a user unit through kardianos with
//     our own unit as the SystemdScript option: Restart=on-failure,
//     RestartSec=2, SuccessExitStatus=0. Without lingering the service stops
//     at logout, so Install warns when `loginctl` reports Linger=no.
//   - Linux without systemd: ~/.config/autostart/tally.desktop.
//   - Windows: a value under HKCU\Software\Microsoft\Windows\CurrentVersion\Run
//     (no admin, no Service Control Manager). It has no crash restart; the
//     hook's lazy spawn on SessionStart covers that.
//
// The files are rendered by this package (RenderLaunchdPlist,
// RenderSystemdUnit, RenderDesktopEntry) and handed to kardianos as complete
// templates without any template actions, so what the tests validate
// (plutil -lint, systemd-analyze verify) is byte for byte what is written.
//
// Every side effect goes through [Manager]; tests use fakes and temp homes
// and never register real autostart.
package autostart

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

// Kind names an autostart mechanism.
type Kind string

// Kind values.
const (
	KindLaunchd Kind = "launchd"
	KindSystemd Kind = "systemd"
	KindXDG     Kind = "xdg-autostart"
	KindRunKey  Kind = "run-key"
)

// EnvSupervisor is set in the daemon's environment by supervised
// registrations ("launchd" or "systemd"), so the daemon knows a service
// manager restarts it (the exit-75 restart strategy of PLAN.md §12.3).
const EnvSupervisor = "TALLY_SUPERVISOR"

// ErrNotSupervised is returned by Start for mechanisms that only run at
// login (Run key, XDG autostart); the caller spawns the daemon itself.
var ErrNotSupervised = errors.New("autostart: this mechanism cannot start the daemon now")

// Spec is what to register.
type Spec struct {
	// Exe is the absolute path of the installed binary (<data>/bin/tally).
	Exe string
	// DataDir is the data directory passed with --data-dir.
	DataDir string
}

// Args are the daemon arguments.
func (s Spec) Args() []string { return runtime.DaemonArgs(s.DataDir) }

func (s Spec) validate() error {
	// "/…" counts as absolute everywhere: the launchd and systemd renderers
	// are exercised by tests on Windows too.
	abs := func(p string) bool { return filepath.IsAbs(p) || strings.HasPrefix(p, "/") }
	if !abs(s.Exe) || !abs(s.DataDir) {
		return fmt.Errorf("autostart: exe %q and data dir %q must be absolute", s.Exe, s.DataDir)
	}
	return nil
}

// Manager registers and removes one autostart mechanism.
type Manager interface {
	// Kind names the mechanism.
	Kind() Kind
	// Location is the file or registry value that holds the registration.
	Location() string
	// Supervised reports whether a service manager restarts a failed daemon.
	Supervised() bool
	// Install writes (or replaces) the registration. notes are things to
	// tell the user, such as the lingering warning on Linux.
	Install(spec Spec) (notes []string, err error)
	// Uninstall removes the registration (stopping a supervised daemon). A
	// missing registration is not an error.
	Uninstall() error
	// Installed reports whether the registration exists.
	Installed() (bool, error)
	// Start asks the service manager to start the daemon now, or returns
	// [ErrNotSupervised].
	Start() error
}

// Env is the environment the managers act on. Tests point it at temp
// directories and fakes.
type Env struct {
	GOOS string
	// Home is the user's home directory.
	Home string
	// ConfigHome is $XDG_CONFIG_HOME, or Home/.config.
	ConfigHome string
	// SystemdUser reports whether a systemd user manager is reachable.
	SystemdUser func() bool
	// Registry opens HKCU keys (Windows).
	Registry winreg.Opener
	// Output runs a command and returns its trimmed stdout (linger check,
	// launchctl kickstart fallback).
	Output func(name string, args ...string) (string, error)
}

// ErrInTest is returned by [DefaultEnv] inside `go test`: tests must build an
// Env from temp directories and fakes, so they can never register real
// autostart on a developer's machine.
var ErrInTest = errors.New("autostart: the real session environment is not available in tests")

// DefaultEnv describes the real user session. It refuses to run inside
// `go test` ([ErrInTest]).
func DefaultEnv() (Env, error) {
	if testing.Testing() {
		return Env{}, ErrInTest
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(cfg) {
		cfg = filepath.Join(home, ".config")
	}
	return Env{
		GOOS:        goruntime.GOOS,
		Home:        home,
		ConfigHome:  cfg,
		SystemdUser: systemdUserReachable,
		Registry:    winreg.OpenCurrentUser,
		Output:      output,
	}, nil
}

func output(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return strings.TrimSpace(string(out)), err
}

func systemdUserReachable() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false
	}
	return exec.Command("systemctl", "--user", "show-environment").Run() == nil
}

// For returns the manager to install with on env's OS.
func For(env Env) (Manager, error) {
	switch env.GOOS {
	case "darwin":
		return newLaunchd(env), nil
	case "linux":
		sd := newSystemd(env)
		if ok, _ := sd.Installed(); ok {
			return sd, nil
		}
		if env.SystemdUser != nil && env.SystemdUser() {
			return sd, nil
		}
		return newXDG(env), nil
	case "windows":
		return newRunKey(env), nil
	}
	return nil, fmt.Errorf("autostart: %s is not supported", env.GOOS)
}

// All returns every manager that may hold a registration on env's OS, for
// uninstall and diagnostics.
func All(env Env) []Manager {
	switch env.GOOS {
	case "darwin":
		return []Manager{newLaunchd(env)}
	case "linux":
		return []Manager{newSystemd(env), newXDG(env)}
	case "windows":
		return []Manager{newRunKey(env)}
	}
	return nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// --- XDG autostart (Linux without systemd) ---

type xdgManager struct{ env Env }

func newXDG(env Env) *xdgManager { return &xdgManager{env: env} }

// XDGAutostartPath is the desktop entry location under configHome.
func XDGAutostartPath(configHome string) string {
	return filepath.Join(configHome, "autostart", runtime.ServiceName+".desktop")
}

func (m *xdgManager) Kind() Kind               { return KindXDG }
func (m *xdgManager) Location() string         { return XDGAutostartPath(m.env.ConfigHome) }
func (m *xdgManager) Supervised() bool         { return false }
func (m *xdgManager) Start() error             { return ErrNotSupervised }
func (m *xdgManager) Installed() (bool, error) { return fileExists(m.Location()) }

func (m *xdgManager) Install(spec Spec) ([]string, error) {
	body, err := RenderDesktopEntry(spec)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(m.Location()), 0o700); err != nil {
		return nil, err
	}
	if err := runtime.WriteFileAtomic(m.Location(), []byte(body), 0o644); err != nil {
		return nil, err
	}
	return []string{"No systemd user manager was found, so tally starts at desktop login (" + m.Location() + ") and is not restarted if it crashes; Claude Code sessions start it on demand."}, nil
}

func (m *xdgManager) Uninstall() error {
	if err := os.Remove(m.Location()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// --- Windows Run key ---

type runKeyManager struct{ env Env }

func newRunKey(env Env) *runKeyManager { return &runKeyManager{env: env} }

func (m *runKeyManager) Kind() Kind { return KindRunKey }
func (m *runKeyManager) Location() string {
	return `HKCU\` + winreg.RunKeyPath + `\` + runtime.ServiceName
}
func (m *runKeyManager) Supervised() bool { return false }
func (m *runKeyManager) Start() error     { return ErrNotSupervised }

func (m *runKeyManager) open() (winreg.Key, error) {
	if m.env.Registry == nil {
		return nil, winreg.ErrUnsupported
	}
	return m.env.Registry(winreg.RunKeyPath)
}

func (m *runKeyManager) Installed() (bool, error) {
	k, err := m.open()
	if err != nil {
		return false, err
	}
	defer k.Close()
	_, _, err = k.GetString(runtime.ServiceName)
	if errors.Is(err, winreg.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (m *runKeyManager) Install(spec Spec) ([]string, error) {
	if err := spec.validate(); err != nil {
		return nil, err
	}
	k, err := m.open()
	if err != nil {
		return nil, err
	}
	defer k.Close()
	return []string{"Windows has no crash restart for per-user autostart; Claude Code sessions restart tally on demand."},
		k.SetString(runtime.ServiceName, RunKeyValue(spec), false)
}

func (m *runKeyManager) Uninstall() error {
	k, err := m.open()
	if err != nil {
		return err
	}
	defer k.Close()
	return k.DeleteValue(runtime.ServiceName)
}

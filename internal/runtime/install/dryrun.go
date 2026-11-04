package install

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
	"github.com/thegoldenmule/tally/internal/runtime/pathenv"
	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

// EnvDryRun names a directory. When set, `tally install` and `tally
// uninstall` do not register real autostart (launchd, systemd, the Windows
// Run key) or edit the real Windows user Path: the autostart registration
// is rendered into <dir>/autostart/ and the registry is a JSON file,
// <dir>/registry.json. Everything else (binary copy, ~/.local/bin link, the
// Claude plugin through the claude on PATH, the daemon) runs for real, so
// the lifecycle test (internal/e2e/lifecycle) can drive the real binary in a
// sandbox and assert on what would have been written.
const EnvDryRun = "TALLY_INSTALL_DRYRUN"

// DryRun returns the autostart managers and PATH editor that write under
// dir (see [EnvDryRun]) instead of the system. home and path are the
// sandbox home and PATH the symlink editor inspects (macOS and Linux).
func DryRun(dir, home, path string) (autostart.Manager, []autostart.Manager, pathenv.Editor, error) {
	if !filepath.IsAbs(dir) {
		return nil, nil, nil, errors.New(EnvDryRun + " must be an absolute directory")
	}
	m := &recordedAutostart{dir: filepath.Join(dir, "autostart")}
	switch goruntime.GOOS {
	case "darwin":
		m.kind, m.name = autostart.KindLaunchd, runtime.ServiceName+".plist"
	case "windows":
		m.kind, m.name = autostart.KindRunKey, runtime.ServiceName+".runvalue"
	default:
		m.kind, m.name = autostart.KindSystemd, runtime.ServiceName+".service"
	}
	var editor pathenv.Editor = pathenv.Symlink{Home: home, PATH: path}
	if goruntime.GOOS == "windows" {
		reg := &winreg.File{Path: filepath.Join(dir, "registry.json")}
		editor = pathenv.Registry{Open: reg.Open}
	}
	return m, []autostart.Manager{m}, editor, nil
}

// recordedAutostart is an autostart.Manager that renders the registration
// the real manager would write into a file, and is never supervised (so
// install starts the daemon itself, detached).
type recordedAutostart struct {
	dir  string
	name string
	kind autostart.Kind
}

func (m *recordedAutostart) Kind() autostart.Kind { return m.kind }
func (m *recordedAutostart) Location() string     { return filepath.Join(m.dir, m.name) }
func (m *recordedAutostart) Supervised() bool     { return false }
func (m *recordedAutostart) Start() error         { return autostart.ErrNotSupervised }

func (m *recordedAutostart) Installed() (bool, error) {
	_, err := os.Stat(m.Location())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (m *recordedAutostart) Install(spec autostart.Spec) ([]string, error) {
	var body string
	var err error
	switch m.kind {
	case autostart.KindLaunchd:
		body, err = autostart.RenderLaunchdPlist(spec)
	case autostart.KindRunKey:
		body = autostart.RunKeyValue(spec)
	default:
		body, err = autostart.RenderSystemdUnit(spec)
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, err
	}
	return []string{"dry run (" + EnvDryRun + "): nothing was registered with the system."},
		runtime.WriteFileAtomic(m.Location(), []byte(body), 0o644)
}

func (m *recordedAutostart) Uninstall() error {
	if err := os.Remove(m.Location()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

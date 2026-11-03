package runtime

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// dataHome mirrors xdg.DataHome from github.com/adrg/xdg v0.5.3: an absolute
// $XDG_DATA_HOME wins (a leading ~ or $HOME is expanded on Unix); otherwise
// ~/Library/Application Support on macOS, the LocalAppData known folder on
// Windows and ~/.local/share elsewhere.
func dataHome() (string, error) {
	home := userHome()
	if v := expandHome(os.Getenv("XDG_DATA_HOME"), home); v != "" && filepath.IsAbs(v) {
		return v, nil
	}
	switch goruntime.GOOS {
	case "windows":
		if v := localAppData(); v != "" {
			return v, nil
		}
		return "", errors.New("runtime: cannot locate %LOCALAPPDATA%; pass --data-dir")
	case "darwin":
		if home == "" {
			return "", errors.New("runtime: no home directory; pass --data-dir")
		}
		return filepath.Join(home, "Library", "Application Support"), nil
	default:
		if home == "" {
			return "", errors.New("runtime: no home directory; pass --data-dir")
		}
		return filepath.Join(home, ".local", "share"), nil
	}
}

// userHome follows adrg/xdg: $HOME (or "/") on Unix, the profile folder on Windows.
func userHome() string {
	if goruntime.GOOS == "windows" {
		return windowsProfile()
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return "/"
}

func expandHome(p, home string) string {
	if p == "" || home == "" {
		return p
	}
	if goruntime.GOOS == "windows" {
		if rest, ok := strings.CutPrefix(p, "%USERPROFILE%"); ok {
			return filepath.Join(home, rest)
		}
		return p
	}
	if p[0] == '~' {
		return filepath.Join(home, p[1:])
	}
	if rest, ok := strings.CutPrefix(p, "$HOME"); ok {
		return filepath.Join(home, rest)
	}
	return p
}

package claudeplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// wellKnownCLIPaths lists where Claude Code is usually installed, for a
// daemon whose PATH is minimal (launchd and systemd user services start
// with little more than /usr/bin:/bin). The list is fixed: a client never
// supplies an executable path.
func wellKnownCLIPaths(goos, home string, getenv func(string) string) []string {
	var dirs []string
	add := func(d ...string) { dirs = append(dirs, d...) }
	exe := "claude"
	switch goos {
	case "windows":
		exe = "claude.exe"
		if v := getenv("APPDATA"); v != "" {
			add(filepath.Join(v, "npm"))
		}
		if v := getenv("LOCALAPPDATA"); v != "" {
			add(filepath.Join(v, "Programs", "claude"), filepath.Join(v, "Microsoft", "WinGet", "Links"), v)
		}
		if home != "" {
			add(filepath.Join(home, ".claude", "local"), filepath.Join(home, ".local", "bin"))
		}
	default:
		if home != "" {
			add(filepath.Join(home, ".claude", "local"), filepath.Join(home, ".local", "bin"), filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"))
		}
		add("/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, filepath.Join(d, exe))
	}
	return out
}

// CLIFallback enables the search of the well-known locations after PATH.
// Tests of code that must not find (or run) the developer's real claude
// turn it off.
var CLIFallback = true

// lookCLI finds claude on PATH, then in the well-known locations. It
// returns "" when there is none.
func lookCLI() string {
	home, _ := os.UserHomeDir()
	return lookCLIWith(goruntime.GOOS, exec.LookPath, home, os.Getenv, func(c string) bool {
		fi, err := os.Stat(c)
		return err == nil && fi.Mode().IsRegular() && (goruntime.GOOS == "windows" || fi.Mode()&0o111 != 0)
	})
}

// lookCLIWith is [lookCLI] with the OS, PATH lookup, home, environment and
// file check given. On Windows a real claude.exe (on PATH, then in the
// well-known locations) wins over a claude.cmd or .bat shim found first
// on PATH: a shim runs through cmd.exe, which parses the arguments again.
// The shim is used only when there is no claude.exe.
func lookCLIWith(goos string, lookPath func(string) (string, error), home string, getenv func(string) string, usable func(string) bool) string {
	if goos == "windows" {
		if p, err := lookPath("claude.exe"); err == nil {
			return p
		}
	}
	p, err := lookPath("claude")
	shim := err == nil && goos == "windows" && isShim(p)
	if err == nil && !shim {
		return p
	}
	if CLIFallback {
		for _, c := range wellKnownCLIPaths(goos, home, getenv) {
			if usable(c) {
				return c
			}
		}
	}
	if shim {
		return p
	}
	return ""
}

// isShim reports whether p is a Windows batch file.
func isShim(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".cmd", ".bat":
		return true
	}
	return false
}

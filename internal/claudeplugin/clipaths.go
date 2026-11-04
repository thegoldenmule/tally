package claudeplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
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
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	if !CLIFallback {
		return ""
	}
	home, _ := os.UserHomeDir()
	for _, c := range wellKnownCLIPaths(goruntime.GOOS, home, os.Getenv) {
		if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() && (goruntime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
			return c
		}
	}
	return ""
}

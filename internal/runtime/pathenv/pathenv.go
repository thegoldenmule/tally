// Package pathenv puts the installed binary on the user's PATH (PLAN.md
// §10.3 step 2), so the user stops running the downloaded copy, which never
// self-updates:
//
//   - macOS/Linux ([Symlink]): link ~/.local/bin/tally to <data>/bin/tally
//     when ~/.local/bin is on PATH; otherwise only report the one line to add.
//     Shell profiles are never edited.
//   - Windows ([Registry]): add <data>\bin to the user Path in
//     HKCU\Environment (keeping its REG_EXPAND_SZ type) and broadcast
//     WM_SETTINGCHANGE.
//
// Both implement [Editor]; tests use temp homes and winreg.Memory.
package pathenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

// Result describes what Add did.
type Result struct {
	// Changed is true when the PATH setup was modified.
	Changed bool
	// Note is a line to show the user (what was done, or what to do).
	Note string
}

// Editor makes `tally` resolve to the installed binary and undoes it.
type Editor interface {
	// Add makes exe (inside binDir) reachable on PATH.
	Add(binDir, exe string) (Result, error)
	// Remove undoes Add. It only removes what points at exe or binDir.
	Remove(binDir, exe string) error
}

// Symlink is the macOS/Linux editor.
type Symlink struct {
	// Home is the user's home directory.
	Home string
	// PATH is the PATH value to inspect (os.Getenv("PATH")).
	PATH string
}

// LinkPath is ~/.local/bin/tally.
func (s Symlink) LinkPath() string { return filepath.Join(s.Home, ".local", "bin", "tally") }

func (s Symlink) onPath(dir string) bool {
	for _, p := range filepath.SplitList(s.PATH) {
		if p != "" && filepath.Clean(p) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Add implements [Editor].
func (s Symlink) Add(binDir, exe string) (Result, error) {
	if s.onPath(binDir) {
		return Result{Note: binDir + " is already on PATH."}, nil
	}
	linkDir := filepath.Dir(s.LinkPath())
	if !s.onPath(linkDir) {
		return Result{Note: "tally is not on your PATH. Add this line to your shell profile:\n  export PATH=" + shellQuote(binDir) + `:"$PATH"`}, nil
	}
	link := s.LinkPath()
	if fi, err := os.Lstat(link); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 {
			return Result{Note: link + " exists and is not a symlink; left it alone. Remove it to use the installed tally."}, nil
		}
		if dest, _ := os.Readlink(link); dest == exe {
			return Result{Note: link + " already points to " + exe + "."}, nil
		}
		if err := os.Remove(link); err != nil {
			return Result{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		return Result{}, err
	}
	if err := os.Symlink(exe, link); err != nil {
		return Result{}, fmt.Errorf("pathenv: link %s: %w", link, err)
	}
	return Result{Changed: true, Note: "Linked " + link + " -> " + exe + "."}, nil
}

// Remove implements [Editor]: it deletes the link only if it points at exe.
func (s Symlink) Remove(_, exe string) error {
	link := s.LinkPath()
	fi, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if dest, _ := os.Readlink(link); dest != exe {
		return nil
	}
	return os.Remove(link)
}

// Registry is the Windows editor.
type Registry struct {
	// Open opens HKCU keys (winreg.OpenCurrentUser in production).
	Open winreg.Opener
	// Broadcast announces the change (winreg.BroadcastEnvironmentChange).
	Broadcast func() error
	// Expand expands %VAR% references for comparison (os.ExpandEnv-like);
	// nil compares the raw text.
	Expand func(string) string
}

const pathValue = "Path"

// Add implements [Editor].
func (r Registry) Add(binDir, _ string) (Result, error) {
	k, err := r.Open(winreg.EnvironmentPath)
	if err != nil {
		return Result{}, err
	}
	defer k.Close()
	cur, expand, err := k.GetString(pathValue)
	if errors.Is(err, winreg.ErrNotExist) {
		cur, expand, err = "", true, nil
	}
	if err != nil {
		return Result{}, err
	}
	next, changed := AddToList(cur, binDir, r.Expand)
	if !changed {
		return Result{Note: binDir + " is already on your user Path."}, nil
	}
	if err := k.SetString(pathValue, next, expand); err != nil {
		return Result{}, err
	}
	r.broadcast()
	return Result{Changed: true, Note: "Added " + binDir + " to your user Path. New terminals will find tally."}, nil
}

// Remove implements [Editor].
func (r Registry) Remove(binDir, _ string) error {
	k, err := r.Open(winreg.EnvironmentPath)
	if err != nil {
		return err
	}
	defer k.Close()
	cur, expand, err := k.GetString(pathValue)
	if errors.Is(err, winreg.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	next, changed := RemoveFromList(cur, binDir, r.Expand)
	if !changed {
		return nil
	}
	if next == "" {
		err = k.DeleteValue(pathValue)
	} else {
		err = k.SetString(pathValue, next, expand)
	}
	if err == nil {
		r.broadcast()
	}
	return err
}

func (r Registry) broadcast() {
	if r.Broadcast != nil {
		_ = r.Broadcast() // best effort: new logons see the change anyway
	}
}

// sameDir compares Windows path entries: case-insensitive, ignoring a
// trailing backslash, after expanding %VAR% references.
func sameDir(a, b string, expand func(string) string) bool {
	norm := func(s string) string {
		if expand != nil {
			s = expand(s)
		}
		s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), `"`))
		s = strings.TrimRight(s, `\/`)
		return strings.ToLower(s)
	}
	return norm(a) == norm(b)
}

// AddToList appends dir to a ';'-separated Windows path list unless it is
// already there, and reports whether it changed the list.
func AddToList(list, dir string, expand func(string) string) (string, bool) {
	for _, e := range strings.Split(list, ";") {
		if e != "" && sameDir(e, dir, expand) {
			return list, false
		}
	}
	trimmed := strings.TrimRight(list, ";")
	if trimmed == "" {
		return dir, true
	}
	return trimmed + ";" + dir, true
}

// RemoveFromList removes every entry equal to dir from a ';'-separated list.
func RemoveFromList(list, dir string, expand func(string) string) (string, bool) {
	parts := strings.Split(list, ";")
	out := parts[:0:0]
	changed := false
	for _, e := range parts {
		if e != "" && sameDir(e, dir, expand) {
			changed = true
			continue
		}
		out = append(out, e)
	}
	return strings.Join(out, ";"), changed
}

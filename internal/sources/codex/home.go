package codex

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Directories under the Codex home (codex-rs/rollout/src/lib.rs).
const (
	SessionsDir         = "sessions"
	ArchivedSessionsDir = "archived_sessions"
)

// maxDepth bounds how deep a scan walks below sessions/ or
// archived_sessions/ (sessions/YYYY/MM/DD/rollout-*.jsonl is 3 levels).
const maxDepth = 4

// DefaultHome is the Codex home the daemon reads: override when not empty
// (the codex.home setting), else $CODEX_HOME, else ~/.codex. It returns ""
// when none can be found.
func DefaultHome(override string) string {
	if override != "" {
		return filepath.Clean(override)
	}
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return filepath.Clean(h)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// Roots are the directories of home that hold session files.
func Roots(home string) []string {
	if home == "" {
		return nil
	}
	return []string{filepath.Join(home, SessionsDir), filepath.Join(home, ArchivedSessionsDir)}
}

// fileKey identifies a session file across a compression rename
// (.jsonl → .jsonl.zst) and a move to archived_sessions/: the ids in its
// name, rollout-<local time>-<thread id>[_<rollout id>].jsonl[.zst].
type fileKey struct {
	// Thread is the thread id; Rollout the reverted rollout id, or "".
	Thread, Rollout string
}

// ID is the codex_offsets key: the thread id, with "_<rollout id>" for a
// reverted thread's file.
func (k fileKey) ID() string {
	if k.Rollout == "" {
		return k.Thread
	}
	return k.Thread + "_" + k.Rollout
}

// parseFileName returns the key of a session file name and whether it is
// compressed; ok is false for anything that is not a Codex session file.
// The layout is codex-rs/rollout/src/rollout_file_name.rs: "rollout-", a
// 19-character local time, "-", then the ids.
func parseFileName(name string) (k fileKey, zst, ok bool) {
	core, zst := strings.CutSuffix(name, ".zst")
	core, ok = strings.CutSuffix(core, ".jsonl")
	if !ok {
		return k, false, false
	}
	core, ok = strings.CutPrefix(core, "rollout-")
	if !ok || len(core) < 21 || core[19] != '-' {
		return k, false, false
	}
	if _, err := time.Parse("2006-01-02T15-04-05", core[:19]); err != nil {
		return k, false, false
	}
	ids := core[20:]
	k.Thread, k.Rollout, _ = strings.Cut(ids, "_")
	if k.Thread == "" || strings.ContainsAny(ids, `/\`) {
		return k, false, false
	}
	return k, zst, true
}

// sessionFile is one session file found by a scan.
type sessionFile struct {
	Path  string
	Key   fileKey
	Zst   bool
	Size  int64
	MTime time.Time
}

// listFiles returns the session files under roots: regular files only
// (no symlinks, FIFOs or devices), at most [maxDepth] levels down, newest
// modification first so live sessions are read before old history.
func listFiles(roots []string) []sessionFile {
	var out []sessionFile
	for _, root := range roots {
		if fi, err := os.Lstat(root); err != nil || !fi.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entry: skip it, keep walking
			}
			if d.IsDir() {
				if p != root && depth(root, p) > maxDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			k, zst, ok := parseFileName(d.Name())
			if !ok {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			out = append(out, sessionFile{Path: p, Key: k, Zst: zst, Size: fi.Size(), MTime: fi.ModTime()})
			return nil
		})
	}
	slices.SortStableFunc(out, func(a, b sessionFile) int {
		if c := b.MTime.Compare(a.MTime); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// statFile returns the sessionFile for path, or false when it is gone,
// not a regular file or not a session file name.
func statFile(path string) (sessionFile, bool) {
	k, zst, ok := parseFileName(filepath.Base(path))
	if !ok {
		return sessionFile{}, false
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return sessionFile{}, false
	}
	return sessionFile{Path: path, Key: k, Zst: zst, Size: fi.Size(), MTime: fi.ModTime()}, true
}

// depth is how many path elements p is below root.
func depth(root, p string) int {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator)) + 1
}

// watchDirs are the directories fsnotify watches under home at now: the
// sessions root, and the year, month and day folders of today and
// yesterday (local time), so a write to a live session is seen within the
// debounce. Older folders are covered by the full rescan.
func watchDirs(home string, now time.Time) []string {
	if home == "" {
		return nil
	}
	sessions := filepath.Join(home, SessionsDir)
	dirs := []string{sessions}
	for _, d := range []time.Time{now, now.AddDate(0, 0, -1)} {
		y, m, day := d.Date()
		ys, ms, ds := fmt.Sprintf("%04d", y), fmt.Sprintf("%02d", int(m)), fmt.Sprintf("%02d", day)
		dirs = append(dirs, filepath.Join(sessions, ys), filepath.Join(sessions, ys, ms), filepath.Join(sessions, ys, ms, ds))
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}

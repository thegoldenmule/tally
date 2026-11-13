package claudeplugin

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"text/template"
	"time"
)

// PluginName is the plugin's name inside the marketplace.
const PluginName = "tally"

// Description is the marketplace and plugin description (validate --strict
// requires one on the marketplace).
const Description = "Local time-tracking capture (generated; do not edit)"

// Rendered file paths, relative to <data>/claude-marketplace (PLAN.md §11.1).
const (
	MarketplaceManifestFile = ".claude-plugin/marketplace.json"
	PluginDir               = "plugins/" + PluginName
	PluginManifestFile      = PluginDir + "/.claude-plugin/plugin.json"
	HooksFile               = PluginDir + "/hooks/hooks.json"
	ReadmeFile              = PluginDir + "/README.md"
	// MCPFile declares the `tally mcp` server (docs/MCP-PLAN.md §3). It is
	// rendered only while the mcp.enabled setting is on.
	MCPFile = PluginDir + "/.mcp.json"
)

// MCPServerName is the server's name in .mcp.json. Claude Code registers it
// as plugin:tally:tally and names its tools mcp__plugin_tally_tally__<tool>.
const MCPServerName = "tally"

// MCPMode says whether a render writes .mcp.json.
type MCPMode int

// MCPMode values. The zero value is MCPUnknown.
const (
	// MCPUnknown keeps whatever .mcp.json is on disk: the renderer cannot
	// read the setting (a CLI render with no daemon), so it neither adds nor
	// removes the file and never flaps against the daemon's render.
	MCPUnknown MCPMode = iota
	// MCPOn renders .mcp.json.
	MCPOn
	// MCPOff leaves it out, so RenderTo removes an old one.
	MCPOff
)

func (m MCPMode) String() string {
	switch m {
	case MCPOn:
		return "on"
	case MCPOff:
		return "off"
	}
	return "unknown"
}

// MCPModeOf maps the mcp.enabled setting to a mode.
func MCPModeOf(enabled bool) MCPMode {
	if enabled {
		return MCPOn
	}
	return MCPOff
}

// HookEvent is one hooks.json registration (PLAN.md §4.1).
type HookEvent struct {
	Name    string
	Matcher string
	Async   bool
	// Timeout in seconds; 0 omits it.
	Timeout int
}

// HookEvents are the events tally registers. SessionStart and SessionEnd are
// sync (SessionStart with timeout 5; a plugin timeout cannot raise
// SessionEnd's 1.5 s budget, so it has none); every other event is async.
// PreToolUse is deliberately absent so a tool can never be blocked.
var HookEvents = []HookEvent{
	{Name: "SessionStart", Timeout: 5},
	{Name: "UserPromptSubmit", Async: true},
	{Name: "Stop", Async: true},
	{Name: "StopFailure", Async: true},
	{Name: "PostToolUse", Matcher: "*", Async: true},
	{Name: "PostToolUseFailure", Matcher: "*", Async: true},
	{Name: "SubagentStart", Async: true},
	{Name: "SubagentStop", Async: true},
	{Name: "Notification", Async: true},
	{Name: "CwdChanged", Async: true},
	{Name: "PreCompact", Async: true},
	{Name: "PostCompact", Async: true},
	{Name: "SessionEnd"},
}

//go:embed template/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"json": func(v any) (string, error) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return "", err
		}
		return strings.TrimSuffix(buf.String(), "\n"), nil
	},
}).ParseFS(templateFS, "template/*.tmpl"))

// RenderConfig is what the generated marketplace depends on.
type RenderConfig struct {
	// DataDir is the tally data directory; the marketplace goes to
	// <DataDir>/claude-marketplace and the hook gets --data-dir DataDir.
	DataDir string
	// Version is the daemon version, written as the plugin version and
	// passed to the hook as --plugin-version.
	Version string
	// Command is the absolute path of the hook executable.
	Command string
	// MCP says whether .mcp.json is rendered (see [MCPMode]).
	MCP MCPMode
	// MCPCommand is the absolute path of the full tally binary the MCP
	// server runs ([MCPCommand]); required when MCP is MCPOn.
	MCPCommand string
}

// templateData feeds the templates.
type templateData struct {
	Marketplace, Plugin, Description, Version, Command, DataDir string
	Args                                                        []string
	Events                                                      []HookEvent
	MCPServer, MCPCommand                                       string
	MCPArgs                                                     []string
}

// HookArgs returns the exec-form arguments of every hook.
func HookArgs(dataDir, version string) []string {
	return []string{"hook", "--data-dir", dataDir, "--plugin-version", version}
}

// MCPArgs returns the exec-form arguments of the MCP server.
func MCPArgs(dataDir string) []string {
	return []string{"mcp", "--data-dir", dataDir}
}

// RenderFiles renders the marketplace in memory: relative slash path →
// content. It is deterministic for a given config.
func RenderFiles(c RenderConfig) (map[string][]byte, error) {
	if c.DataDir == "" || c.Version == "" || c.Command == "" {
		return nil, errors.New("claudeplugin: render needs DataDir, Version and Command")
	}
	if !filepath.IsAbs(c.Command) {
		return nil, fmt.Errorf("claudeplugin: hook command %q is not absolute", c.Command)
	}
	if !filepath.IsAbs(c.DataDir) {
		// The hook would write spool files relative to Claude's cwd (a repo).
		return nil, fmt.Errorf("claudeplugin: data directory %q is not absolute", c.DataDir)
	}
	d := templateData{
		Marketplace: MarketplaceName, Plugin: PluginName, Description: Description,
		Version: c.Version, Command: c.Command, DataDir: c.DataDir,
		Args: HookArgs(c.DataDir, c.Version), Events: HookEvents,
	}
	tmpls := map[string]string{
		MarketplaceManifestFile: "marketplace.json.tmpl",
		PluginManifestFile:      "plugin.json.tmpl",
		HooksFile:               "hooks.json.tmpl",
		ReadmeFile:              "README.md.tmpl",
	}
	if c.MCP == MCPOn {
		switch {
		case !filepath.IsAbs(c.MCPCommand):
			return nil, fmt.Errorf("claudeplugin: MCP command %q is not absolute", c.MCPCommand)
		case isHookBinary(c.MCPCommand):
			// The split hook binary has no `mcp` command.
			return nil, fmt.Errorf("claudeplugin: MCP command %q is the hook-only binary", c.MCPCommand)
		}
		d.MCPServer, d.MCPCommand, d.MCPArgs = MCPServerName, c.MCPCommand, MCPArgs(c.DataDir)
		tmpls[MCPFile] = "mcp.json.tmpl"
	}
	out := map[string][]byte{}
	for path, tmpl := range tmpls {
		var buf bytes.Buffer
		if err := templates.ExecuteTemplate(&buf, tmpl, d); err != nil {
			return nil, fmt.Errorf("claudeplugin: render %s: %w", path, err)
		}
		if strings.HasSuffix(path, ".json") {
			// Normalize and prove it is JSON.
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, buf.Bytes(), "", "  "); err != nil {
				return nil, fmt.Errorf("claudeplugin: render %s: invalid JSON: %w", path, err)
			}
			pretty.WriteByte('\n')
			buf = pretty
		}
		out[path] = buf.Bytes()
	}
	if err := ValidateHooksJSON(out[HooksFile]); err != nil {
		return nil, err
	}
	return out, nil
}

// swapOrder replaces files so that the hooks and the MCP server change
// before the version that announces them, and the marketplace manifest last.
var swapOrder = []string{ReadmeFile, HooksFile, MCPFile, PluginManifestFile, MarketplaceManifestFile}

// KeepMCP adds the .mcp.json already under dir (<data>/claude-marketplace)
// to files, byte for byte, so that RenderTo neither removes nor rewrites
// it: what an [MCPUnknown] render does. A missing file stays missing.
func KeepMCP(dir string, files map[string][]byte) error {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(MCPFile)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("claudeplugin: %w", err)
	}
	files[MCPFile] = b
	return nil
}

// MCPSummary is the one-line MCP state `tally claude status`, `tally claude
// mcp status` and doctor print: "mcp: on|off|unknown, rendered: yes|no".
func MCPSummary(mode MCPMode, rendered bool) string {
	r := "no"
	if rendered {
		r = "yes"
	}
	return fmt.Sprintf("mcp: %s, rendered: %s", mode, r)
}

// MCPAdvice says how to fix a .mcp.json that disagrees with the setting
// ("" when they agree or the setting is unknown). The daemon renders on
// start, so a restart re-renders with the setting it reads.
func MCPAdvice(mode MCPMode, rendered bool) string {
	switch {
	case mode == MCPOn && !rendered:
		return "MCP is on but .mcp.json is not rendered: run `tally restart` to re-render the plugin."
	case mode == MCPOff && rendered:
		return "MCP is off but .mcp.json is still rendered: run `tally restart` to re-render the plugin."
	}
	return ""
}

// MCPRendered reports whether .mcp.json is rendered under dir
// (<data>/claude-marketplace).
func MCPRendered(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(MCPFile)))
	return err == nil && fi.Mode().IsRegular()
}

// RenderTo writes files into dir (<data>/claude-marketplace) without ever
// removing the live plugin folder: C0 found that a session starting while
// the folder is missing loads no hooks at all ("cache-miss"). The files are
// rendered into a temp directory beside dir first; a missing dir is then
// created by one rename, and an existing one gets each file replaced by an
// atomic rename. Files under dir that are no longer rendered are removed
// afterwards. It reports whether anything changed.
func RenderTo(dir string, files map[string][]byte) (changed bool, err error) {
	if !filepath.IsAbs(dir) {
		return false, fmt.Errorf("claudeplugin: marketplace directory %q is not absolute", dir)
	}
	if same, err := sameTree(dir, files); err != nil {
		return false, err
	} else if same {
		return false, nil
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, fmt.Errorf("claudeplugin: %w", err)
	}
	cleanStaleTemps(parent, filepath.Base(dir))
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+".tmp-")
	if err != nil {
		return false, fmt.Errorf("claudeplugin: %w", err)
	}
	defer os.RemoveAll(tmp)
	for rel, data := range files {
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return false, fmt.Errorf("claudeplugin: %w", err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return false, fmt.Errorf("claudeplugin: %w", err)
		}
	}

	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(tmp, dir); err == nil {
			return true, nil
		}
		// Lost a race with another renderer; fall through to the file swap.
	}
	order := slices.Clone(swapOrder)
	for rel := range files {
		if !slices.Contains(order, rel) {
			order = append([]string{rel}, order...)
		}
	}
	for _, rel := range order {
		if _, ok := files[rel]; !ok {
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return false, fmt.Errorf("claudeplugin: %w", err)
		}
		if err := renameRetry(filepath.Join(tmp, filepath.FromSlash(rel)), dst); err != nil {
			return false, fmt.Errorf("claudeplugin: replace %s: %w", rel, err)
		}
	}
	removeStale(dir, files)
	return true, nil
}

// sameTree reports whether dir holds exactly files.
func sameTree(dir string, files map[string][]byte) (bool, error) {
	seen := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		want, ok := files[filepath.ToSlash(rel)]
		if !ok {
			return errDiffers
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return errDiffers
		}
		seen++
		return nil
	})
	switch {
	case errors.Is(err, errDiffers), errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("claudeplugin: %w", err)
	}
	return seen == len(files), nil
}

var errDiffers = errors.New("differs")

// removeStale deletes files under dir that are not rendered, then empty
// directories that no rendered file needs.
func removeStale(dir string, files map[string][]byte) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				dirs = append(dirs, p)
			}
			return nil
		}
		if _, ok := files[rel]; !ok {
			_ = os.Remove(p)
		}
		return nil
	})
	slices.Reverse(dirs) // deepest first
	for _, d := range dirs {
		_ = os.Remove(d) // fails (and is kept) unless empty
	}
}

// cleanStaleTemps removes temp dirs left by a crashed render.
func cleanStaleTemps(parent, base string) {
	matches, _ := filepath.Glob(filepath.Join(parent, "."+base+".tmp-*"))
	for _, m := range matches {
		if fi, err := os.Stat(m); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.RemoveAll(m)
		}
	}
}

// renameRetry renames src over dst. On Windows a reader without
// FILE_SHARE_DELETE (Claude Code reading hooks.json at that instant) makes
// the replace fail transiently, so it retries briefly.
func renameRetry(src, dst string) error {
	var err error
	for i := range 20 {
		if err = os.Rename(src, dst); err == nil || goruntime.GOOS != "windows" {
			return err
		}
		time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
	}
	return err
}

// HookCommand picks the hook executable for dataDir: a split tally-hook
// binary is preferred when it exists (PLAN.md §4.3 cold start), first in
// <data>/bin, then beside exe; otherwise <data>/bin/tally, otherwise exe
// itself (the path as invoked, made absolute; symlinks are not resolved).
func HookCommand(dataDir, exe string) string {
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	if exe != "" {
		// Absolute, but symlinks are kept on purpose: resolving
		// /opt/homebrew/bin/tally would pin a Cellar/<version> path that
		// `brew upgrade` deletes, and then no hook would run.
		if a, err := filepath.Abs(exe); err == nil {
			exe = a
		}
	}
	candidates := []string{filepath.Join(dataDir, "bin", "tally-hook"+suffix)}
	if exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "tally-hook"+suffix))
	}
	candidates = append(candidates, filepath.Join(dataDir, "bin", "tally"+suffix))
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() {
			return c
		}
	}
	return exe
}

// MCPCommand picks the executable of the MCP server for dataDir:
// <data>/bin/tally[.exe] when it exists, otherwise exe (made absolute;
// symlinks are kept, for the same Homebrew reason as [HookCommand]). It
// never returns the split tally-hook binary, which has no `mcp` command:
// with only that to offer it returns "".
func MCPCommand(dataDir, exe string) string {
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	installed := filepath.Join(dataDir, "bin", "tally"+suffix)
	if fi, err := os.Stat(installed); err == nil && fi.Mode().IsRegular() {
		return installed
	}
	if exe == "" || isHookBinary(exe) {
		return ""
	}
	if a, err := filepath.Abs(exe); err == nil {
		exe = a
	}
	return exe
}

// isHookBinary reports whether p names the split tally-hook binary.
func isHookBinary(p string) bool {
	base := filepath.Base(p)
	if goruntime.GOOS == "windows" {
		base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	}
	return base == "tally-hook"
}

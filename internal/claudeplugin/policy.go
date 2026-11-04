package claudeplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// DefaultCleanupPeriodDays is Claude Code's transcript retention default.
const DefaultCleanupPeriodDays = 30

// ManagedSettingsDir returns the OS directory of Claude Code's managed
// settings (PLAN.md Appendix A.1): managed-settings.json and
// managed-settings.d/*.json live there.
func ManagedSettingsDir() string {
	switch goruntime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		pf := os.Getenv("ProgramFiles")
		if pf == "" {
			pf = `C:\Program Files`
		}
		return filepath.Join(pf, "ClaudeCode")
	default:
		return "/etc/claude-code"
	}
}

func (m *CLIManager) managedSettingsDir() string {
	if m.cfg.ManagedSettingsDir != "" {
		return m.cfg.ManagedSettingsDir
	}
	return ManagedSettingsDir()
}

// settingsFile is one parsed settings file.
type settingsFile struct {
	path    string
	managed bool
	values  map[string]json.RawMessage
}

func readSettings(path string, managed bool) (settingsFile, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return settingsFile{}, false
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(b, &v) != nil {
		return settingsFile{}, false
	}
	return settingsFile{path: path, managed: managed, values: v}, true
}

// CheckPolicy reads (never writes) the managed settings in managedDir and
// the user settings in claudeConfigDir and lists every setting that stops
// tally's plugin hooks (PLAN.md §11.4): allowManagedHooksOnly,
// disableAllHooks, strictPluginOnlyCustomization, strictKnownMarketplaces
// without tally-local, blockedMarketplaces naming it, and
// enabledPlugins["tally@tally-local"] == false. The MDM profile and the
// Windows policy registry key are not read.
func CheckPolicy(claudeConfigDir, managedDir, marketplaceDir string) []PolicyBlocker {
	var files []settingsFile
	if managedDir != "" {
		paths := []string{filepath.Join(managedDir, "managed-settings.json")}
		more, _ := filepath.Glob(filepath.Join(managedDir, "managed-settings.d", "*.json"))
		slices.Sort(more)
		for _, p := range append(paths, more...) {
			if f, ok := readSettings(p, true); ok {
				files = append(files, f)
			}
		}
	}
	if claudeConfigDir != "" {
		if f, ok := readSettings(filepath.Join(claudeConfigDir, "settings.json"), false); ok {
			files = append(files, f)
		}
	}
	out := []PolicyBlocker{}
	add := func(f settingsFile, setting, detail string) {
		out = append(out, PolicyBlocker{Setting: setting, File: f.path, Detail: detail})
	}
	for _, f := range files {
		if f.managed && isTrue(f.values["allowManagedHooksOnly"]) {
			add(f, "allowManagedHooksOnly", "Only managed hooks run; plugin hooks are ignored.")
		}
		if isTrue(f.values["disableAllHooks"]) {
			add(f, "disableAllHooks", "All hooks are disabled.")
		}
		if f.managed && truthy(f.values["strictPluginOnlyCustomization"]) {
			add(f, "strictPluginOnlyCustomization", "Customization is restricted by policy; ask your administrator to allow the tally-local plugin.")
		}
		if raw, ok := f.values["strictKnownMarketplaces"]; ok && f.managed && !isNull(raw) && !mentions(raw, marketplaceDir) {
			add(f, "strictKnownMarketplaces", "Only listed marketplaces may be added, and tally-local is not listed.")
		}
		if raw, ok := f.values["blockedMarketplaces"]; ok && mentions(raw, marketplaceDir) {
			add(f, "blockedMarketplaces", "The tally-local marketplace is blocked.")
		}
		if raw, ok := f.values["enabledPlugins"]; ok {
			var ep map[string]json.RawMessage
			if json.Unmarshal(raw, &ep) == nil && isFalse(ep[PluginID]) {
				add(f, "enabledPlugins", PluginID+" is disabled.")
			}
		}
	}
	return out
}

func isTrue(raw json.RawMessage) bool { var b bool; return json.Unmarshal(raw, &b) == nil && b }
func isFalse(raw json.RawMessage) bool {
	var b bool
	return raw != nil && json.Unmarshal(raw, &b) == nil && !b
}
func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// truthy is true for true, a non-empty string, array or object.
func truthy(raw json.RawMessage) bool {
	var v any
	if raw == nil || json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return false
}

// mentions reports whether any string inside raw names the tally-local
// marketplace or its directory.
func mentions(raw json.RawMessage, marketplaceDir string) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	var walk func(any) bool
	walk = func(v any) bool {
		switch x := v.(type) {
		case string:
			return x == MarketplaceName || (marketplaceDir != "" && samePath(x, marketplaceDir))
		case []any:
			return slices.ContainsFunc(x, walk)
		case map[string]any:
			for k, e := range x {
				if k == MarketplaceName || walk(e) {
					return true
				}
			}
		}
		return false
	}
	return walk(v)
}

// Transcripts describes Claude's transcript store under claudeConfigDir:
// projects/<dir>/<session>.jsonl, the cleanupPeriodDays user setting
// (default 30) and the date of the oldest transcript still on disk.
func Transcripts(claudeConfigDir string) TranscriptInfo {
	t := TranscriptInfo{CleanupPeriodDays: DefaultCleanupPeriodDays}
	if claudeConfigDir == "" {
		return t
	}
	t.Root = filepath.Join(claudeConfigDir, "projects")
	if f, ok := readSettings(filepath.Join(claudeConfigDir, "settings.json"), false); ok {
		var days int
		if raw, ok := f.values["cleanupPeriodDays"]; ok && json.Unmarshal(raw, &days) == nil && days > 0 {
			t.CleanupPeriodDays = days
		}
	}
	var oldest time.Time
	dirs, _ := os.ReadDir(t.Root)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(t.Root, d.Name()))
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			if fi, err := f.Info(); err == nil && (oldest.IsZero() || fi.ModTime().Before(oldest)) {
				oldest = fi.ModTime()
			}
		}
	}
	if !oldest.IsZero() {
		d := model.DateOf(oldest.Local())
		t.OldestAvailable = &d
	}
	return t
}

// SetTranscriptRetention implements [Manager]: it backs up
// <claude config>/settings.json to settings.json.tally-backup-<UTC time>
// and sets only cleanupPeriodDays, keeping every other key and its order.
// The caller must have the user's explicit confirmation (PLAN.md §7.2).
func (m *CLIManager) SetTranscriptRetention(_ context.Context, days int) error {
	if days < 1 {
		return fmt.Errorf("claudeplugin: retention must be at least 1 day, got %d", days)
	}
	if m.cfg.ClaudeConfigDir == "" {
		return errors.New("claudeplugin: unknown Claude config directory")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	settings := filepath.Join(m.cfg.ClaudeConfigDir, "settings.json")
	// A symlinked settings.json (dotfiles repos) is edited at its target:
	// the temp-then-rename below would otherwise replace the link itself.
	path := settings
	if target, err := filepath.EvalSymlinks(settings); err == nil {
		path = target
	}
	mode := fs.FileMode(0o600)
	orig, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		orig = []byte("{}")
	case err != nil:
		return fmt.Errorf("claudeplugin: %w", err)
	default:
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
		if _, err := writeBackup(settings+".tally-backup-"+m.cfg.Now().UTC().Format("20060102T150405Z"), orig, mode); err != nil {
			return fmt.Errorf("claudeplugin: backup settings: %w", err)
		}
	}
	updated, err := setTopLevelKey(orig, "cleanupPeriodDays", []byte(fmt.Sprint(days)))
	if err != nil {
		return fmt.Errorf("claudeplugin: %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("claudeplugin: %w", err)
	}
	tmp := path + ".tally-tmp"
	if err := os.WriteFile(tmp, updated, mode); err != nil {
		return fmt.Errorf("claudeplugin: %w", err)
	}
	if err := renameRetry(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("claudeplugin: %w", err)
	}
	return nil
}

// writeBackup creates base (or base-1, base-2, …) exclusively, so two
// edits within one second never overwrite the earlier, pristine backup.
func writeBackup(base string, data []byte, mode fs.FileMode) (string, error) {
	for i := 0; i < 1000; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(name)
			return "", werr
		}
		return name, nil
	}
	return "", fmt.Errorf("too many backups named %s", base)
}

// setTopLevelKey replaces (or appends) key in a JSON object, keeping the
// other members and their order, and re-indents with two spaces.
func setTopLevelKey(doc []byte, key string, val json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("settings are not a JSON object")
	}
	type member struct {
		k string
		v json.RawMessage
	}
	var ms []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		ms = append(ms, member{k, v})
	}
	found := false
	for i := range ms {
		if ms[i].k == key {
			ms[i].v, found = val, true
		}
	}
	if !found {
		ms = append(ms, member{key, val})
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, mb := range ms {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(mb.k)
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(mb.v)
	}
	buf.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, buf.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

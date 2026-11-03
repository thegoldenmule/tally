package claudeplugin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testConfig(t *testing.T) RenderConfig {
	t.Helper()
	data := filepath.Join(t.TempDir(), "Application Support", "tally")
	return RenderConfig{DataDir: data, Version: "0.3.0", Command: filepath.Join(data, "bin", "tally")}
}

func TestRenderFiles(t *testing.T) {
	c := testConfig(t)
	files, err := RenderFiles(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{MarketplaceManifestFile, PluginManifestFile, HooksFile, ReadmeFile}
	if got := slices.Sorted(func(yield func(string) bool) {
		for k := range files {
			if !yield(k) {
				return
			}
		}
	}); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("files %v", got)
	}
	var mkt struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Owner       struct{ Name string }
		Plugins     []struct{ Name, Source string }
	}
	mustUnmarshal(t, files[MarketplaceManifestFile], &mkt)
	if mkt.Name != MarketplaceName || mkt.Description == "" || mkt.Owner.Name == "" || len(mkt.Plugins) != 1 || mkt.Plugins[0].Source != "./plugins/tally" {
		t.Errorf("marketplace.json %+v", mkt)
	}
	var plug struct {
		Name, Version, Description string
		Author                     struct{ Name string }
	}
	mustUnmarshal(t, files[PluginManifestFile], &plug)
	if plug.Name != PluginName || plug.Version != "0.3.0" || plug.Author.Name == "" || plug.Description == "" {
		t.Errorf("plugin.json %+v", plug)
	}
	var hooks hooksFile
	mustUnmarshal(t, files[HooksFile], &hooks)
	if len(hooks.Hooks) != len(HookEvents) {
		t.Errorf("%d events", len(hooks.Hooks))
	}
	for _, e := range HookEvents {
		h := hooks.Hooks[e.Name][0].Hooks[0]
		if h.Command != c.Command || !slices.Equal(h.Args, []string{"hook", "--data-dir", c.DataDir, "--plugin-version", "0.3.0"}) {
			t.Errorf("%s: %+v", e.Name, h)
		}
	}
	if m := hooks.Hooks["PostToolUse"][0].Matcher; m == nil || *m != "*" {
		t.Error("PostToolUse matcher")
	}
	again, _ := RenderFiles(c)
	for k := range files {
		if string(files[k]) != string(again[k]) {
			t.Errorf("%s is not deterministic", k)
		}
	}
	// Windows paths and quotes are JSON-escaped, not mangled.
	c.Command = `C:\Users\Me "Q"\AppData\Local\tally\bin\tally.exe`
	c.DataDir = `C:\Users\Me "Q"\AppData\Local\tally`
	if filepath.IsAbs(c.Command) {
		files, err = RenderFiles(c)
		if err != nil {
			t.Fatal(err)
		}
		mustUnmarshal(t, files[HooksFile], &hooks)
		if hooks.Hooks["Stop"][0].Hooks[0].Command != c.Command {
			t.Error("windows path mangled")
		}
	}
	if _, err := RenderFiles(RenderConfig{DataDir: "/d", Version: "1", Command: "tally"}); err == nil {
		t.Error("relative command accepted")
	}
}

func mustUnmarshal(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%v in %s", err, b)
	}
}

func TestValidateHooksJSON(t *testing.T) {
	files, err := RenderFiles(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	good := string(files[HooksFile])
	cases := map[string]func(string) string{
		"unknown key": func(s string) string { return strings.Replace(s, `"async": true`, `"asyncc": true`, 1) },
		"unknown event": func(s string) string {
			return strings.Replace(s, `"Stop": [`, `"Bogus": [{"hooks":[{"type":"command","command":"/x","args":["a"],"async":true}]}], "Stop": [`, 1)
		},
		"sync async event": func(s string) string { return strings.Replace(s, `"async": true`, `"async": false`, 1) },
		"async session end": func(s string) string {
			i := strings.Index(s, `"SessionEnd"`)
			return s[:i] + strings.Replace(s[i:], `"args"`, `"async": true, "args"`, 1)
		},
		"session start timeout": func(s string) string { return strings.Replace(s, `"timeout": 5`, `"timeout": 600`, 1) },
		"pre tool use": func(s string) string {
			return strings.Replace(s, `"Stop": [`, `"PreToolUse": [{"hooks":[{"type":"command","command":"/x","args":["a"],"async":true}]}], "Stop": [`, 1)
		},
		"missing event": func(s string) string {
			var f map[string]any
			_ = json.Unmarshal([]byte(s), &f)
			delete(f["hooks"].(map[string]any), "SessionEnd")
			b, _ := json.Marshal(f)
			return string(b)
		},
	}
	if err := ValidateHooksJSON([]byte(good)); err != nil {
		t.Fatalf("rendered hooks.json invalid: %v", err)
	}
	for name, mutate := range cases {
		bad := mutate(good)
		if bad == good {
			t.Fatalf("%s: mutation did nothing", name)
		}
		if err := ValidateHooksJSON([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRenderToAtomic(t *testing.T) {
	c := testConfig(t)
	dir := filepath.Join(c.DataDir, "claude-marketplace")
	files, err := RenderFiles(c)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := RenderTo(dir, files); err != nil || !changed {
		t.Fatalf("first render %v %v", changed, err)
	}
	if changed, err := RenderTo(dir, files); err != nil || changed {
		t.Fatalf("idempotent render %v %v", changed, err)
	}
	stale := filepath.Join(dir, PluginDir, "old", "leftover.txt")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := RenderTo(dir, files); err != nil || !changed {
		t.Fatalf("render over stale file %v %v", changed, err)
	}
	if _, err := os.Stat(filepath.Dir(stale)); !os.IsNotExist(err) {
		t.Error("stale file or dir not removed")
	}

	// Re-render many versions while a "session" keeps reading the live files:
	// the plugin folder and its manifests must never be missing.
	var missing atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, rel := range []string{PluginManifestFile, HooksFile, MarketplaceManifestFile} {
				// Only "does not exist" counts: on Windows a read can hit a
				// transient sharing violation while the file is replaced.
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); os.IsNotExist(err) {
					missing.Add(1)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(PluginDir))); os.IsNotExist(err) {
				missing.Add(1)
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
	for i := range 40 {
		c.Version = "0.3." + string(rune('a'+i%26)) + "-" + time.Now().Format("150405.000000")
		files, err := RenderFiles(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RenderTo(dir, files); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if n := missing.Load(); n != 0 {
		t.Errorf("live plugin files were missing %d times during re-render", n)
	}
	if tmps, _ := filepath.Glob(filepath.Join(c.DataDir, ".claude-marketplace.tmp-*")); len(tmps) != 0 {
		t.Errorf("temp dirs left: %v", tmps)
	}
	b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(PluginManifestFile)))
	if !strings.Contains(string(b), c.Version) {
		t.Errorf("final version not rendered: %s", b)
	}
}

func TestHookCommand(t *testing.T) {
	data := t.TempDir()
	exeDir := t.TempDir()
	exe := filepath.Join(exeDir, "tally")
	if got := HookCommand(data, exe); got != exe {
		t.Errorf("fallback = %s", got)
	}
	installed := filepath.Join(data, "bin", "tally"+exeSuffixForTest())
	touch(t, installed)
	if got := HookCommand(data, exe); got != installed {
		t.Errorf("installed = %s", got)
	}
	split := filepath.Join(exeDir, "tally-hook"+exeSuffixForTest())
	touch(t, split)
	if got := HookCommand(data, exe); got != split {
		t.Errorf("split beside exe = %s", got)
	}
	splitInstalled := filepath.Join(data, "bin", "tally-hook"+exeSuffixForTest())
	touch(t, splitInstalled)
	if got := HookCommand(data, exe); got != splitInstalled {
		t.Errorf("installed split = %s", got)
	}
}

// TestHookCommandKeepsSymlinks: a Homebrew-style symlink must stay as is,
// because the Cellar path it points to is deleted by `brew upgrade`.
func TestHookCommandKeepsSymlinks(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "Cellar", "tally", "0.3.0", "bin", "tally")
	touch(t, target)
	link := filepath.Join(root, "bin", "tally")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got := HookCommand(filepath.Join(root, "data"), link); got != link {
		t.Errorf("HookCommand = %s, want the symlink %s", got, link)
	}
}

func exeSuffixForTest() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

// claudeCLI returns the claude executable or skips the test.
func claudeCLI(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude CLI not on PATH")
	}
	return p
}

// isolatedClaudeEnv is the environment for every real claude call in tests:
// an empty CLAUDE_CONFIG_DIR, so nothing touches the user's real config, and
// no inherited Claude session variables.
func isolatedClaudeEnv(t *testing.T) []string {
	t.Helper()
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "CLAUDECODE" || strings.HasPrefix(k, "CLAUDE_") || k == "AI_AGENT" || k == "ANTHROPIC_API_KEY" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "CLAUDE_CONFIG_DIR="+t.TempDir())
}

// TestClaudeValidateStrict validates the rendered marketplace and plugin
// with the real CLI (PLAN.md §11.1). Skipped without `claude`.
func TestClaudeValidateStrict(t *testing.T) {
	claude := claudeCLI(t)
	c := testConfig(t)
	dir := filepath.Join(c.DataDir, "claude-marketplace")
	for _, version := range []string{"0.3.0", "0.3.1-rc.1+abc", "dev", "ac90229-dirty"} {
		c.Version = version
		files, err := RenderFiles(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RenderTo(dir, files); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{dir, filepath.Join(dir, filepath.FromSlash(PluginDir))} {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			cmd := exec.CommandContext(ctx, claude, "plugin", "validate", target, "--strict")
			cmd.Env = isolatedClaudeEnv(t)
			out, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Errorf("validate --strict %s (version %s): %v\n%s", target, version, err, out)
			}
		}
	}
}

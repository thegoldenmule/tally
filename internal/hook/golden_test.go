package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/spool"
)

const fixtureDir = "../../testdata/fixtures/hooks"

// fakeRepos creates the anonymized fixture repos under a temp root and
// returns a FindGit that resolves fixture cwds (/Users/me/src/...) there.
func fakeRepos(t *testing.T) func(string) *spool.Git {
	t.Helper()
	root := gitmeta.CanonicalRoot(t.TempDir())
	for repo, head := range map[string]string{
		"Users/me/src/acme-api": "ref: refs/heads/feature/ABC-123\n",
		"Users/me/src/acme-web": "ref: refs/heads/main\n",
	} {
		dir := filepath.Join(root, filepath.FromSlash(repo), ".git")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte(head), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func(cwd string) *spool.Git {
		g := FindGit(filepath.Join(root, filepath.FromSlash(cwd)))
		if g != nil {
			g.RepoRoot = filepath.ToSlash(strings.TrimPrefix(g.RepoRoot, root))
			g.RepoID = "" // the legacy golden spool format omits the captured ID
		}
		return g
	}
}

// envFrom returns a LookupEnv over m plus the noise Claude Code really sets
// (which must never be recorded).
func envFrom(m map[string]string) func(string) (string, bool) {
	all := map[string]string{
		"CLAUDECODE":                   "1",
		"CLAUDE_CODE_CHILD_SESSION":    "1",
		"CLAUDE_CODE_MESSAGING_TOKEN":  "00000000000000000000000000000000",
		"CLAUDE_CODE_MESSAGING_SOCKET": "/tmp/cc-socks/1.sock",
		"CLAUDE_PLUGIN_DATA":           "/Users/me/.claude/plugins/data/tally-tally-local",
		"CLAUDE_ENV_FILE":              "/Users/me/.claude/session-env/x/sessionstart-hook-1.sh",
		"HOME":                         "/Users/me",
	}
	for k, v := range m {
		all[k] = v
	}
	return func(k string) (string, bool) { v, ok := all[k]; return v, ok }
}

// normalize removes the synthetic or per-run fields from a decoded record.
func normalize(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "received_at", "pid", "ppid", "os"} {
		if _, ok := m[k]; !ok {
			t.Errorf("record lacks %s", k)
		}
		delete(m, k)
	}
	if p, ok := m["payload"].(map[string]any); ok {
		if tr, ok := p["tool_response"].(map[string]any); ok {
			if n, ok := tr["_bytes"].(float64); !ok || n <= 0 {
				t.Errorf("tool_response._bytes = %v", tr["_bytes"])
			}
			delete(tr, "_bytes")
		}
	}
	return m
}

// fixtures lists every top-level C0 payload fixture.
func fixtures(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(fixtureDir, "*.json"))
	if err != nil || len(names) < 40 {
		t.Fatalf("fixtures: %v (%d)", err, len(names))
	}
	return names
}

// TestFixturesRoundTrip runs every raw C0 payload through the hook and
// compares the spool record with the reference record in spool/.
func TestFixturesRoundTrip(t *testing.T) {
	findGit := fakeRepos(t)
	for _, path := range fixtures(t) {
		name := filepath.Base(path)
		t.Run(strings.TrimSuffix(name, ".json"), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			goldenRaw, err := os.ReadFile(filepath.Join(fixtureDir, "spool", name))
			if err != nil {
				t.Fatal(err)
			}
			var golden spool.Record
			if err := json.Unmarshal(goldenRaw, &golden); err != nil {
				t.Fatal(err)
			}
			data := t.TempDir()
			var ensured bool
			res, err := Run(Options{
				DataDir: data, PluginVersion: golden.PluginVersion, HookVersion: golden.HookVersion,
				Stdin: bytes.NewReader(raw), LookupEnv: envFrom(golden.Env), FindGit: findGit,
				EnsureDaemon: func(runtime.Paths) error { ensured = true; return nil },
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if ensured != strings.HasPrefix(name, "SessionStart.") {
				t.Errorf("EnsureDaemon called = %v for %s", ensured, name)
			}
			got, err := os.ReadFile(res.Path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := spool.Parse(got); err != nil {
				t.Fatalf("spool.Parse: %v", err)
			}
			if g, w := normalize(t, got), normalize(t, goldenRaw); !reflect.DeepEqual(g, w) {
				gj, _ := json.MarshalIndent(g, "", "  ")
				wj, _ := json.MarshalIndent(w, "", "  ")
				t.Fatalf("record differs from golden\n got: %s\nwant: %s", gj, wj)
			}
			assertKeyOrder(t, raw, res.Record.Payload)
		})
	}
}

// assertKeyOrder checks that the payload keeps the input's key order.
func assertKeyOrder(t *testing.T, in, out []byte) {
	t.Helper()
	ino, err := parseObject(in)
	if err != nil {
		t.Fatal(err)
	}
	outo, err := parseObject(out)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, m := range ino {
		if _, ok := outo.get(m.key); ok {
			want = append(want, m.key)
		}
	}
	var got []string
	for _, m := range outo {
		got = append(got, m.key)
	}
	if !slices.Equal(got, want) {
		t.Errorf("payload key order %v, want %v", got, want)
	}
}

// TestReceivedAtAndID checks the per-run fields the golden test normalizes.
func TestReceivedAtAndID(t *testing.T) {
	now := time.Date(2026, 11, 3, 15, 4, 19, 123456789, time.FixedZone("x", 3600))
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "Stop.json"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(Options{
		DataDir: t.TempDir(), Stdin: bytes.NewReader(raw), Now: func() time.Time { return now },
		LookupEnv: envFrom(nil), PID: 11, PPID: 22, FindGit: func(string) *spool.Git { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	r := res.Record
	if !r.ReceivedAt.Equal(now) || r.ReceivedAt.Location() != time.UTC {
		t.Errorf("received_at %v", r.ReceivedAt)
	}
	if r.PID != 11 || r.PPID != 22 || r.Git != nil {
		t.Errorf("pid/ppid/git %d %d %v", r.PID, r.PPID, r.Git)
	}
	if id, err := ulid.ParseStrict(r.ID); err != nil || ulid.Time(id.Time()).UnixMilli() != now.UnixMilli() {
		t.Errorf("id %s does not encode received_at (%v)", r.ID, err)
	}
	if filepath.Base(res.Path) != r.ID+".json" || filepath.Base(filepath.Dir(res.Path)) != spool.IncomingDir {
		t.Errorf("path %s", res.Path)
	}
	if len(r.Env) != 0 {
		t.Errorf("env %v: only allowlisted variables may be recorded", r.Env)
	}
}

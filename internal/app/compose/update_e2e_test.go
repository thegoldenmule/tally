package compose_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

// The Phase 3 real-update test (PLAN.md §15.3 Phase 3 step 5): two real
// tally binaries, vN = 1.0.0 and vN+1 = 1.1.0, built with the tally_e2e tag
// (a second's HealthyAfter, a crash switch, and for 1.1.0 one probe
// migration) and an ephemeral signing key trusted through the TrustedKeys
// ldflag. vN+1 is published to a file:// source; a running vN daemon on a
// fixture database applies it over the API. The daemons get a scratch
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, no claude CLI on PATH, and no
// supervisor, so the restart is update.Takeover.

const (
	vN    = "1.0.0"
	vNext = "1.1.0"
)

var (
	buildOnce sync.Once
	builtN    []byte
	builtNext []byte
	buildErr  error
	buildKey  updatetest.Key
)

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := scenario.Root() // <module>/testdata/fixtures/days
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(root)))
}

func exeName() string {
	if goruntime.GOOS == "windows" {
		return "tally.exe"
	}
	return "tally"
}

// binaries builds vN and vN+1 once per test run.
func binaries(t *testing.T) (key updatetest.Key, n, next []byte) {
	t.Helper()
	buildOnce.Do(func() {
		buildKey = updatetest.NewKey(t)
		dir, err := os.MkdirTemp("", "tally-e2e-build-")
		if err != nil {
			buildErr = err
			return
		}
		defer os.RemoveAll(dir)
		build := func(version string, probe bool) ([]byte, error) {
			ld := "-X main.version=" + version + " -X github.com/thegoldenmule/tally/internal/update.TrustedKeys=" + buildKey.PublicLine()
			if probe {
				ld += " -X github.com/thegoldenmule/tally/internal/store/migrations.e2eProbe=1"
			}
			out := filepath.Join(dir, version, exeName())
			cmd := exec.Command("go", "build", "-tags", "tally_e2e", "-ldflags", ld, "-o", out, ".")
			cmd.Dir = moduleRoot(t)
			if b, err := cmd.CombinedOutput(); err != nil {
				return nil, errors.New(string(b))
			}
			return os.ReadFile(out)
		}
		if builtN, buildErr = build(vN, false); buildErr == nil {
			builtNext, buildErr = build(vNext, true)
		}
	})
	if buildErr != nil {
		t.Fatalf("build: %v", buildErr)
	}
	return buildKey, builtN, builtNext
}

type updateRig struct {
	t       *testing.T
	p       runtime.Paths
	home    string
	source  string
	env     []string
	proc    *exec.Cmd
	exited  chan struct{} // closed once proc has exited; exitErr is set then
	exitErr error
}

// newRig installs vN as <data>/bin/tally on the single-repo fixture DB,
// with update.source pointing at a file:// directory holding vN+1.
func newRig(t *testing.T, extraEnv ...string) *updateRig {
	if testing.Short() {
		t.Skip("builds two tally binaries")
	}
	key, n, next := binaries(t)
	r := &updateRig{t: t, p: runtime.NewPaths(t.TempDir(), suffix()), home: t.TempDir(), source: t.TempDir()}
	root, _ := scenario.Root()
	sc, err := scenario.Load(filepath.Join(root, "single-repo"))
	if err != nil {
		t.Fatal(err)
	}
	if err := scenario.StageEvents(context.Background(), sc, r.p); err != nil {
		t.Fatal(err)
	}
	r.appendSetting("update.source", update.FileURL(r.source))
	if err := os.MkdirAll(filepath.Dir(r.p.Bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.p.Bin, n, 0o755); err != nil {
		t.Fatal(err)
	}
	updatetest.Write(t, r.source, updatetest.Release{Tag: "v" + vNext, Binary: next, Key: &key})

	path := "/usr/bin:/bin" // the OS's own directories only: no claude CLI
	if sys := os.Getenv("SystemRoot"); sys != "" {
		path = filepath.Join(sys, "System32") + ";" + sys
	}
	r.env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		return k == "HOME" || k == "USERPROFILE" || k == "PATH" || k == "TALLY_SUPERVISOR" || k == "TALLY_PORT" ||
			k == runtime.EnvDataDir || strings.HasPrefix(k, "CLAUDE") || strings.HasPrefix(k, "CODEX")
	})
	r.env = append(r.env, "HOME="+r.home, "USERPROFILE="+r.home, "CLAUDE_CONFIG_DIR="+filepath.Join(r.home, ".claude"),
		"CODEX_HOME="+filepath.Join(r.home, ".codex"),
		"PATH="+path, "TALLY_E2E_HEALTHY_AFTER=1s", "TALLY_E2E_TAKEOVER_TIMEOUT=15s")
	r.env = append(r.env, extraEnv...)
	t.Cleanup(r.stopAll)
	return r
}

func suffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func (r *updateRig) appendSetting(key string, v any) {
	r.t.Helper()
	reg, _ := projectors.Registry()
	d, err := store.Open(context.Background(), r.p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		r.t.Fatal(err)
	}
	defer d.Close()
	raw, _ := json.Marshal(v)
	dr, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: raw},
		events.Meta{OccurredAt: time.Now().UTC(), Source: events.SourceUser})
	if _, err := d.Append(context.Background(), []events.Draft{dr}); err != nil {
		r.t.Fatal(err)
	}
}

// start runs <data>/bin/tally daemon and waits for daemon.json.
func (r *updateRig) start() runtime.DaemonInfo {
	r.t.Helper()
	r.proc = exec.Command(r.p.Bin, "daemon", "--data-dir", r.p.DataDir, "--port", "0")
	r.proc.Env, r.proc.Dir = r.env, r.p.DataDir
	if err := r.proc.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.exited = make(chan struct{})
	go func(c *exec.Cmd, done chan struct{}) { r.exitErr = c.Wait(); close(done) }(r.proc, r.exited)
	return r.waitDaemon(func(i runtime.DaemonInfo) bool { return i.PID == r.proc.Process.Pid })
}

// waitDaemon waits until daemon.json names a live daemon matching ok.
func (r *updateRig) waitDaemon(ok func(runtime.DaemonInfo) bool) runtime.DaemonInfo {
	r.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		if info, err := runtime.ReadDaemonInfo(r.p); err == nil && ok(info) {
			if c, err := client.Connect(r.p); err == nil {
				if h, err := c.Health(context.Background()); err == nil && h.PID == info.PID {
					return info
				}
			}
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(r.p.DaemonLog)
			r.t.Fatalf("no matching daemon; daemon.log:\n%s", log)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (r *updateRig) post(path string) (int, []byte) {
	r.t.Helper()
	c, err := client.Connect(r.p)
	if err != nil {
		r.t.Fatal(err)
	}
	tok, _ := runtime.ReadToken(r.p)
	req, _ := http.NewRequest(http.MethodPost, c.BaseURL()+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.Bytes()
}

// stopAll stops whatever daemon runs on the data dir (`tally stop`), and
// reaps or kills the one this test started.
func (r *updateRig) stopAll() {
	if _, err := os.Stat(r.p.Bin); err == nil {
		stop := exec.Command(r.p.Bin, "stop", "--data-dir", r.p.DataDir)
		stop.Env = r.env
		_ = stop.Run()
	}
	if r.proc != nil {
		select {
		case <-r.exited:
		case <-time.After(20 * time.Second):
			_ = r.proc.Process.Kill()
			<-r.exited
			r.t.Error("daemon did not stop; killed")
		}
	}
}

// events reads every envelope of type typ (the daemon must be stopped or
// the read just races harmlessly with WAL readers).
func (r *updateRig) events(typ string) []events.Envelope {
	r.t.Helper()
	d, err := store.OpenReadOnly(context.Background(), r.p.DB)
	if err != nil {
		r.t.Fatal(err)
	}
	defer d.Close()
	all, err := d.ReadAfter(context.Background(), 0, 1<<20)
	if err != nil {
		r.t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(e events.Envelope) bool { return e.Type != typ })
}

func (r *updateRig) schema() int64 {
	r.t.Helper()
	d, err := store.OpenReadOnly(context.Background(), r.p.DB)
	if err != nil {
		r.t.Fatal(err)
	}
	defer d.Close()
	var v int64
	if err := d.ReadDB().QueryRow(`SELECT MAX(version_id) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		r.t.Fatal(err)
	}
	return v
}

func (r *updateRig) state() update.State {
	r.t.Helper()
	st, err := update.ReadState(r.p.UpdateState)
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// TestRealUpdate: vN applies vN+1 over the API, hands over with a takeover,
// and vN+1 migrates the fixture database (pre-migrate backup recorded),
// appends system.updated and marks update-ok.
func TestRealUpdate(t *testing.T) {
	r := newRig(t)
	old := r.start()
	if code, body := r.post("/api/system/update/check"); code != 200 || !bytes.Contains(body, []byte(vNext)) {
		t.Fatalf("check: %d %s", code, body)
	}
	if code, body := r.post("/api/system/update/apply"); code != http.StatusAccepted {
		t.Fatalf("apply: %d %s", code, body)
	}
	// vN exits 0 once the takeover child is healthy.
	select {
	case <-r.exited:
		if r.exitErr != nil {
			log, _ := os.ReadFile(r.p.DaemonLog)
			t.Fatalf("vN exit: %v\n%s", r.exitErr, log)
		}
	case <-time.After(120 * time.Second):
		t.Fatal("vN did not hand over")
	}
	info := r.waitDaemon(func(i runtime.DaemonInfo) bool { return i.Version == vNext && i.PID != old.PID })
	st := r.state()
	if !st.UpdateOK || st.To != vNext || st.From != vN || st.PreMigrateBackup == "" {
		t.Fatalf("update state %+v", st)
	}
	if _, err := os.Stat(st.PreMigrateBackup); err != nil {
		t.Fatalf("pre-migrate backup: %v", err)
	}
	r.stopAll()
	if _, err := runtime.ReadDaemonInfo(r.p); !errors.Is(err, runtime.ErrNoDaemon) {
		t.Fatalf("daemon %d still running: %v", info.PID, err)
	}
	if v := r.schema(); v != 99990 {
		t.Fatalf("schema %d, want the probe migration", v)
	}
	var updated events.SystemUpdatedV1
	ups := r.events(events.TypeSystemUpdated)
	if len(ups) != 1 || json.Unmarshal(ups[0].Data, &updated) != nil || updated.From != vN || updated.To != vNext {
		t.Fatalf("system.updated %+v", ups)
	}
	if len(r.events(events.TypeSystemMigrated)) == 0 {
		t.Fatal("no system.migrated")
	}
	if len(r.events(events.TypeRuleCreated)) == 0 {
		t.Fatal("fixture events lost")
	}
}

// TestRealUpdateRollback: vN+1 fails its start right after migrating and
// appending events; the takeover parent (vN) relocks, restores the
// pre-migrate backup, re-appends the newer events with system.updated
// {rolled_back}, puts vN back in bin/ and keeps serving.
func TestRealUpdateRollback(t *testing.T) {
	r := newRig(t, "TALLY_E2E_CRASH_VERSION="+vNext)
	_, n, _ := binaries(t)
	old := r.start()
	if code, body := r.post("/api/system/update/apply"); code != http.StatusAccepted {
		t.Fatalf("apply: %d %s", code, body)
	}
	// The same vN process serves again after the failed takeover.
	deadline := time.Now().Add(120 * time.Second)
	for {
		st, _ := update.ReadState(r.p.UpdateState)
		if st.RolledBack {
			break
		}
		select {
		case <-r.exited:
			log, _ := os.ReadFile(r.p.DaemonLog)
			t.Fatalf("vN exited (%v) instead of continuing:\n%s", r.exitErr, log)
		default:
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(r.p.DaemonLog)
			t.Fatalf("no rollback; state %+v\n%s", st, log)
		}
		time.Sleep(100 * time.Millisecond)
	}
	info := r.waitDaemon(func(i runtime.DaemonInfo) bool { return i.PID == old.PID && i.Version == vN })
	_ = info
	st := r.state()
	if !slices.Contains(st.SkipVersions, vNext) {
		t.Fatalf("1.1.0 not skipped: %+v", st)
	}
	if b, _ := os.ReadFile(r.p.Bin); !bytes.Equal(b, n) {
		t.Fatal("bin/tally is not vN again")
	}
	r.stopAll()
	if v := r.schema(); v == 99990 {
		t.Fatal("the probe migration survived the rollback")
	}
	// vN+1's own start events were re-appended onto the restored backup.
	var sawNext bool
	for _, e := range r.events(events.TypeSystemDaemonStarted) {
		var p events.SystemDaemonStartedV1
		if json.Unmarshal(e.Data, &p) == nil && p.Version == vNext {
			sawNext = true
		}
	}
	if !sawNext {
		t.Fatal("vN+1's system.daemon_started was not re-appended")
	}
	var rolledBack bool
	for _, e := range r.events(events.TypeSystemUpdated) {
		var p events.SystemUpdatedV1
		if json.Unmarshal(e.Data, &p) == nil && p.RolledBack {
			rolledBack = true
		}
	}
	if !rolledBack {
		t.Fatal("no system.updated {rolled_back: true}")
	}
	if len(r.events(events.TypeRuleCreated)) == 0 {
		t.Fatal("fixture events lost")
	}
}

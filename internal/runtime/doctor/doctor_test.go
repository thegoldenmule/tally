package doctor

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
)

func statuses(r Report) map[string]Status {
	m := map[string]Status{}
	for _, res := range r.Results {
		m[res.Name] = res.Status
	}
	return m
}

func testEnv(t *testing.T) Env {
	t.Helper()
	return Env{
		Paths:    runtime.NewPaths(filepath.Join(t.TempDir(), "tally"), ""),
		Version:  "v-test",
		Exe:      "/downloads/tally",
		GOOS:     goruntime.GOOS,
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
		Now:      func() time.Time { return time.Date(2026, 11, 3, 9, 0, 0, 0, time.Local) },
	}
}

// TestDoctorSnapshot pins the built-in checks' verdicts on a fresh machine
// and after a partial setup (PLAN.md §16 "doctor snapshot").
func TestDoctorSnapshot(t *testing.T) {
	env := testEnv(t)
	ctx := context.Background()
	r := Run(ctx, env, Builtin())
	want := map[string]Status{
		"data_dir": Fail, "auth_token": Warn, "daemon": Warn, "lock": Skip, "autostart": Skip,
		"binary": Warn, "path": Warn, "spool": OK,
	}
	got := statuses(r)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("fresh: %s = %s, want %s", k, got[k], v)
		}
	}
	if r.OK {
		t.Error("fresh install reported OK")
	}

	if err := runtime.EnsureDirs(env.Paths); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.LoadOrCreateToken(env.Paths); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(env.Paths.SpoolQuarantine, "01J.json"), []byte("{}"), 0o600)
	_ = os.WriteFile(filepath.Join(env.Paths.SpoolIncoming, "01K.json"), []byte("{}"), 0o600)
	r = Run(ctx, env, Builtin())
	got = statuses(r)
	for k, v := range map[string]Status{"data_dir": OK, "auth_token": OK, "spool": Warn, "logs": OK} {
		if got[k] != v {
			t.Errorf("set up: %s = %s, want %s (%+v)", k, got[k], v, r.Results)
		}
	}
	var buf bytes.Buffer
	r.Print(&buf)
	if !strings.Contains(buf.String(), "1 record waiting, 1 record quarantined") || !strings.Contains(buf.String(), "[warn]") {
		t.Fatalf("print:\n%s", buf.String())
	}
}

func TestRegisterExtendsAndRecovers(t *testing.T) {
	Register(Check{Name: "test_extension", Run: func(context.Context, Env) Result {
		return Result{Status: Warn, Detail: "from another package"}
	}})
	Register(Check{Name: "test_panics", Run: func(context.Context, Env) Result { panic("boom") }})
	defer func() {
		mu.Lock()
		registered = nil
		mu.Unlock()
	}()
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration accepted")
		}
	}()
	r := Run(context.Background(), testEnv(t), Checks())
	got := statuses(r)
	if got["test_extension"] != Warn || got["test_panics"] != Fail || len(r.Results) != len(Builtin())+2 {
		t.Fatalf("%+v", r.Results)
	}
	Register(Check{Name: "test_extension"})
}

func TestWriteBundle(t *testing.T) {
	env := testEnv(t)
	_ = runtime.EnsureDirs(env.Paths)
	_, _ = runtime.LoadOrCreateToken(env.Paths)
	_ = os.WriteFile(env.Paths.DaemonLog, []byte(`{"msg":"hello"}`+"\n"), 0o600)
	r := Run(context.Background(), env, Builtin())
	path := filepath.Join(t.TempDir(), "doctor.zip")
	if err := WriteBundle(path, r, env); err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(path, r, env); err == nil {
		t.Fatal("overwrote an existing bundle")
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "report.json,logs/daemon.log" {
		t.Fatalf("bundle has %v (no token, db or spool allowed)", names)
	}
}

// A clock at UTC named UTC looks like an unset system zone; the fix names
// where the timezone setting is in the UI.
func TestClockUnsetZone(t *testing.T) {
	env := testEnv(t)
	env.Now = func() time.Time { return time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC) }
	r := checkClock(context.Background(), env)
	if r.Status != Warn || !strings.Contains(r.Fix, "Settings → Preferences") {
		t.Fatalf("clock: %+v", r)
	}
}

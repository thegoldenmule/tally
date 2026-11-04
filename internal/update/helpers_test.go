package update

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// newPaths returns a fresh data directory layout with bin/ created.
func newPaths(t *testing.T) runtime.Paths {
	t.Helper()
	p := runtime.NewPaths(t.TempDir(), exeSuffix())
	for _, d := range []string{filepath.Dir(p.Bin), p.Backups} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func writeFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func keys(ks ...updatetest.Key) []minisign.PublicKey {
	out := make([]minisign.PublicKey, len(ks))
	for i, k := range ks {
		out[i] = k.Public
	}
	return out
}

func mustState(t *testing.T, p runtime.Paths) State {
	t.Helper()
	st, err := ReadState(p.UpdateState)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// --- stub daemon binaries ---

// stubVersions are the stub daemon builds: the installed version and the
// update. Behaviour is chosen per run by stubEnv, not per build.
var stubVersions = []string{"1.0.0", "1.1.0"}

var (
	stubOnce  sync.Once
	stubPaths map[string]string
	stubErr   error
	stubDir   string
)

// buildStubs builds testdata/stubdaemon once per version, concurrently.
func buildStubs() {
	goBin, err := exec.LookPath("go")
	if err != nil {
		stubErr = err
		return
	}
	stubPaths = map[string]string{}
	errs := make([]error, len(stubVersions))
	var wg sync.WaitGroup
	for i, v := range stubVersions {
		out := filepath.Join(stubDir, "stub-"+v+exeSuffix())
		stubPaths[v] = out
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(goBin, "build", "-o", out, "-ldflags", "-X main.version="+v, "./testdata/stubdaemon")
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			if b, err := cmd.CombinedOutput(); err != nil {
				errs[i] = fmt.Errorf("build stub %s: %v\n%s", v, err, b)
			}
		}()
	}
	wg.Wait()
	stubErr = errors.Join(errs...)
}

// stubBinary returns the content of the stub daemon built as version.
func stubBinary(t *testing.T, version string) []byte {
	t.Helper()
	if testing.Short() {
		t.Skip("builds stub binaries")
	}
	stubOnce.Do(buildStubs)
	if stubErr != nil {
		t.Fatal(stubErr)
	}
	return readFile(t, stubPaths[version])
}

// stubEnv is the environment of stub processes: newMode is the behaviour of
// 1.1.0 (ok, crash or hang); 1.0.0 is always ok. Health is marked quickly.
func stubEnv(newMode string) []string {
	return append(os.Environ(), "STUB_MODE_1_1_0="+newMode, "STUB_HEALTH_AFTER=10ms")
}

func TestMain(m *testing.M) {
	d, err := os.MkdirTemp("", "tally-update-stubs-")
	if err != nil {
		panic(err)
	}
	stubDir = d
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}

// runDaemon runs bin/tally daemon once (as a service manager would) with env
// and returns its exit code.
func runDaemon(t *testing.T, p runtime.Paths, env []string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Bin, "daemon", "--data-dir", p.DataDir)
	cmd.Env = env
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	t.Fatalf("run daemon: %v", err)
	return -1
}

// binVersion runs `bin/tally --version`.
func binVersion(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		t.Fatalf("%s --version: %v", path, err)
	}
	return string(trimNL(out))
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// --- databases ---

// newDB creates a migrated database at path with n events on stream s.
func newDB(t *testing.T, path string, n int) {
	t.Helper()
	ctx := context.Background()
	d, err := sql.Open("sqlite", store.DSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	if _, _, err := store.Migrate(ctx, d, migrations.FS); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		insertEvent(t, d, fmt.Sprintf("old-%02d", i), "session:a")
	}
}

func insertEvent(t *testing.T, d *sql.DB, id, stream string) {
	t.Helper()
	ctx := context.Background()
	q := db.New(d)
	v, err := q.StreamVersion(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC).Add(time.Duration(v) * time.Minute).Format(store.TimeLayout)
	data, _ := json.Marshal(map[string]any{"n": v + 1, "id": id})
	if _, err := q.InsertEvent(ctx, db.InsertEventParams{
		ID: id, Stream: stream, StreamVersion: v + 1, Type: "test.event", TypeVersion: 1,
		OccurredAt: ts, RecordedAt: ts, Source: "hook", Data: string(data),
	}); err != nil {
		t.Fatal(err)
	}
}

// addEvents appends events (and one blob) to the database at path.
func addEvents(t *testing.T, path string, ids ...string) {
	t.Helper()
	d, err := openDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, id := range ids {
		insertEvent(t, d, id, "session:b")
	}
	if err := db.New(d).PutBlob(context.Background(), db.PutBlobParams{
		ID: "blob-" + ids[0], Kind: "prompt", Bytes: []byte("prompt text"), CreatedAt: time.Now().UTC().Format(store.TimeLayout),
	}); err != nil {
		t.Fatal(err)
	}
}

// vacuumInto writes a backup of the database at src to dst.
func vacuumInto(t *testing.T, src, dst string) {
	t.Helper()
	d, err := openDB(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`VACUUM INTO ?`, dst); err != nil {
		t.Fatal(err)
	}
}

type dbEvent struct {
	ID, Stream, Type string
	Version          int64
	Data             string
}

// dbEvents lists every event of the database at path in seq order.
func dbEvents(t *testing.T, path string) []dbEvent {
	t.Helper()
	d, err := openDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := db.New(d).ReadAfterSeq(context.Background(), db.ReadAfterSeqParams{AfterSeq: 0, MaxRows: 10000})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]dbEvent, len(rows))
	for i, r := range rows {
		out[i] = dbEvent{ID: r.ID, Stream: r.Stream, Type: r.Type, Version: r.StreamVersion, Data: r.Data}
	}
	return out
}

func hasBlob(t *testing.T, path, id string) bool {
	t.Helper()
	d, err := openDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = db.New(d).GetBlob(context.Background(), id)
	return err == nil
}

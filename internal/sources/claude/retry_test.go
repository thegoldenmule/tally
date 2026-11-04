package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// Records younger than the settle window wait for a later pass.
func TestSettleWindow(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	var last time.Time
	for _, n := range names {
		b, _ := os.ReadFile(filepath.Join(sp, spool.IncomingDir, n))
		rec, err := spool.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		if rec.ReceivedAt.After(last) {
			last = rec.ReceivedAt
		}
	}
	// One second after the newest record: it is deferred, the rest go in.
	now := last.Add(time.Second)
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit, Now: func() time.Time { return now }})
	st, err := ing.IngestOnce(ctx)
	if err != nil || st.Deferred != 1 || st.Ingested != len(names)-1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	if left, _ := ing.reader.Pending(); len(left) != 1 {
		t.Fatalf("left %v", left)
	}
	now = last.Add(24 * time.Hour)
	st, err = ing.IngestOnce(ctx)
	if err != nil || st.Deferred != 0 {
		t.Fatalf("later pass %+v %v", st, err)
	}
	if n, _ := d.MaxSeq(ctx); n == 0 {
		t.Fatal("nothing ingested")
	}
	if left, _ := ing.reader.Pending(); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// failingStore fails every command.
type failingStore struct{ *storetest.Memory }

func (failingStore) Command(context.Context, func(context.Context, store.Tx) ([]events.Draft, error)) ([]events.Envelope, error) {
	return nil, errors.New("disk on fire")
}

// A record that fails to commit MaxAttempts passes in a row is quarantined.
func TestQuarantineAfterRepeatedFailures(t *testing.T) {
	sp, names := stage(t, "single-repo")
	ing := New(Options{Store: failingStore{storetest.NewMemory()}, Spool: sp, GitInfo: fixtureGit, BatchSize: 4})
	for pass := 1; pass < MaxAttempts; pass++ {
		st, err := ing.IngestOnce(ctx)
		if err != nil || st.Failed != len(names) || st.Quarantined != 0 {
			t.Fatalf("pass %d: %+v %v", pass, st, err)
		}
	}
	st, err := ing.IngestOnce(ctx)
	if err != nil || st.Quarantined != len(names) {
		t.Fatalf("final pass %+v %v", st, err)
	}
	if n, _ := ing.QuarantineCount(); n != len(names) {
		t.Fatalf("quarantined %d", n)
	}
	b, err := os.ReadFile(filepath.Join(sp, spool.QuarantineDir, names[0]+".error.txt"))
	if err != nil || len(b) == 0 {
		t.Fatalf("reason file: %v", err)
	}
}

// An unreadable file (permissions; a sharing violation on Windows) stays
// in incoming and is not quarantined.
func TestUnreadableFileStaysInPlace(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	locked := filepath.Join(sp, spool.IncomingDir, names[0])
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	ing := New(Options{Store: d, Spool: sp, GitInfo: fixtureGit})
	st, err := ing.IngestOnce(ctx)
	if err != nil || st.Failed != 1 || st.Quarantined != 0 || st.Ingested != len(names)-1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	if _, err := os.Stat(locked); err != nil {
		t.Fatal("unreadable file was moved")
	}
	_ = os.Chmod(locked, 0o600)
	if st, err := ing.IngestOnce(ctx); err != nil || st.Ingested != 1 {
		t.Fatalf("after unlock %+v %v", st, err)
	}
}

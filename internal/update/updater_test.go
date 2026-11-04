package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

// fileUpdater returns an updater over a file:// source in dir.
func fileUpdater(t *testing.T, p Options, dir string) *Updater {
	t.Helper()
	src, err := ParseSource(FileURL(dir), SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p.Source = src
	u, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestApplyFromFileSource(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("v1.1.0 binary"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("v1.0.0 binary"))
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k), Now: func() time.Time { return now }}, dir)

	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Available || res.Latest.Version != "1.1.0" || res.Current != "1.0.0" {
		t.Fatalf("%+v", res)
	}
	st, err := u.Apply(context.Background(), ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := State{From: "1.0.0", To: "1.1.0", StartedAt: now}
	if !reflect.DeepEqual(st, want) || !reflect.DeepEqual(mustState(t, p), want) {
		t.Fatalf("state %+v / %+v, want %+v", st, mustState(t, p), want)
	}
	if string(readFile(t, p.Bin)) != "v1.1.0 binary" || string(readFile(t, p.BinPrev)) != "v1.0.0 binary" {
		t.Fatal("binary not replaced by rename with OldSavePath")
	}
	info, err := os.Stat(p.Bin)
	if err != nil {
		t.Fatal(err)
	}
	if goruntime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("new binary not executable: %v", info.Mode())
	}

	// A second apply is refused until the switch has its update-ok (M5).
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("apply while pending: %v", err)
	}
	if _, err := MarkOK(p.UpdateState, "1.1.0", now); err != nil {
		t.Fatal(err)
	}

	// Now running 1.1.0: nothing newer.
	u2 := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.1.0", Keys: keys(k)}, dir)
	if res, err := u2.Check(context.Background()); err != nil || res.Available {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u2.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("same version: %v", err)
	}
}

// Every refusal leaves the installed binary, bin/tally.prev and
// update-state.json untouched.
func TestApplyRefusesUnverified(t *testing.T) {
	good, other := updatetest.NewKey(t), updatetest.NewKey(t)
	cases := []struct {
		name string
		rel  updatetest.Release
		want error
	}{
		{"unsigned", updatetest.Release{}, ErrUnsigned},
		{"untrusted key", updatetest.Release{Key: &other}, ErrUntrustedKey},
		{"tampered checksums", updatetest.Release{Key: &good, TamperChecksums: true}, ErrBadSignature},
		{"mismatched archive", updatetest.Release{Key: &good, TamperArchive: true}, ErrChecksumMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.rel.Tag, c.rel.Binary = "v1.1.0", []byte("evil")
			updatetest.Write(t, dir, c.rel)
			p := newPaths(t)
			writeFile(t, p.Bin, []byte("current"))
			u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(good)}, dir)
			_, err := u.Apply(context.Background(), ApplyOptions{})
			if !errors.Is(err, c.want) || !errors.Is(err, ErrVerification) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if string(readFile(t, p.Bin)) != "current" {
				t.Fatal("binary changed")
			}
			for _, f := range []string{p.BinPrev, p.UpdateState} {
				if _, err := os.Stat(f); !os.IsNotExist(err) {
					t.Fatalf("%s exists after a refused update", f)
				}
			}
		})
	}
}

func TestChannelsAndSkip(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("a"), Key: &k})
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.2.0-beta.1", Binary: []byte("b"), Key: &k})
	p := newPaths(t)
	for ch, want := range map[model.UpdateChannel]string{model.ChannelStable: "1.1.0", model.ChannelBeta: "1.2.0-beta.1"} {
		u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k), Channel: ch}, dir)
		res, err := u.Check(context.Background())
		if err != nil || res.Latest == nil || res.Latest.Version != want {
			t.Fatalf("%s: %+v %v", ch, res, err)
		}
	}

	// A rolled-back version is not offered again.
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", RolledBack: true, SkipVersions: []string{"1.1.0"}}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.Bin, []byte("cur"))
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, dir)
	res, err := u.Check(context.Background())
	if err != nil || res.Available || !res.Skipped {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrNoUpdate) {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{IgnoreSkip: true}); err != nil {
		t.Fatal(err)
	}
}

func TestApplyGuards(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("a"), Key: &k})
	p := newPaths(t)

	// Downgrade: running 2.0.0, the source only has 1.1.0.
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "2.0.0", Keys: keys(k)}, dir)
	if res, err := u.Check(context.Background()); err != nil || res.Available {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrDowngrade) {
		t.Fatal(err)
	}

	// Not installed: no bin/tally to replace.
	u = fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, dir)
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatal(err)
	}

	// No platform asset.
	u = fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k), OS: "plan9", Arch: "mips"}, dir)
	if res, err := u.Check(context.Background()); err != nil || res.Latest != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrNoUpdate) {
		t.Fatal(err)
	}

	// Dev builds (non-semver versions) accept any release.
	if !isNewer("1.1.0", "dev") || !isNewer("1.1.0", "37dc284") || isNewer("garbage", "1.0.0") || isNewer("1.0.0", "v1.0.0") {
		t.Fatal("isNewer")
	}

	if _, err := New(Options{}); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
}

func TestApplyFile(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	archive := updatetest.Write(t, dir, updatetest.Release{Tag: "v1.3.0", Binary: []byte("from file"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("cur"))
	st, err := ApplyFile(context.Background(), Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, archive)
	if err != nil {
		t.Fatal(err)
	}
	if st.To != "1.3.0" || string(readFile(t, p.Bin)) != "from file" {
		t.Fatalf("%+v", st)
	}
	if _, err := MarkOK(p.UpdateState, "1.3.0", time.Now()); err != nil {
		t.Fatal(err)
	}

	// Still verified: unsigned and mismatched archives are refused.
	bad := t.TempDir()
	unsigned := updatetest.Write(t, bad, updatetest.Release{Tag: "v1.4.0", Binary: []byte("x")})
	if _, err := ApplyFile(context.Background(), Options{Paths: p, CurrentVersion: "1.3.0", Keys: keys(k)}, unsigned); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned: %v", err)
	}
	tampered := updatetest.Write(t, t.TempDir(), updatetest.Release{Tag: "v1.4.0", Binary: []byte("x"), Key: &k, TamperArchive: true})
	if _, err := ApplyFile(context.Background(), Options{Paths: p, CurrentVersion: "1.3.0", Keys: keys(k)}, tampered); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("tampered: %v", err)
	}
	if string(readFile(t, p.Bin)) != "from file" {
		t.Fatal("binary changed by a refused update")
	}
	if _, err := ApplyFile(context.Background(), Options{Paths: p, CurrentVersion: "1.3.0", Keys: keys(k)}, filepath.Join(bad, "nope.tar.gz")); err == nil {
		t.Fatal("bad name accepted")
	}
}

// Apply flushes the installed binary and bin/ (the renames) to disk.
func TestSyncInstalled(t *testing.T) {
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("new"))
	if err := syncInstalled(p.Bin); err != nil {
		t.Fatal(err)
	}
	if err := syncInstalled(p.Bin + ".missing"); err == nil {
		t.Fatal("no error for a missing binary")
	}
}

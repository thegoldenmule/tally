package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

func TestServiceCheckApplyRollback(t *testing.T) {
	k := updatetest.NewKey(t)
	rels := t.TempDir()
	updatetest.Write(t, rels, updatetest.Release{Tag: "v1.1.0", Binary: []byte("new"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("old"))

	var mu sync.Mutex
	var seen []apitypes.UpdateState
	restarts := 0
	set := model.UpdateSettings{Source: FileURL(rels), Channel: model.ChannelStable, CheckInterval: model.Duration(24 * time.Hour)}
	s := NewService(ServiceOptions{
		Paths: p, Version: "1.0.0", Keys: keys(k),
		Settings: func() model.UpdateSettings { return set },
		OnStatus: func(st apitypes.UpdateStatus) { mu.Lock(); seen = append(seen, st.State); mu.Unlock() },
		Restart:  func(context.Context) error { restarts++; return nil },
	})
	if st := s.Status(); st.State != apitypes.UpdateIdle || st.CanRollback || st.CurrentVersion != "1.0.0" {
		t.Fatalf("%+v", st)
	}
	st, err := s.Check(context.Background())
	if err != nil || st.State != apitypes.UpdateAvailable || st.LatestVersion != "1.1.0" || st.CheckedAt == nil || st.Source != set.Source || st.Channel != "stable" {
		t.Fatalf("%+v %v", st, err)
	}
	st, err = s.Apply(context.Background())
	if err != nil || st.State != apitypes.UpdateRestarting || !st.CanRollback || restarts != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	if string(readFile(t, p.Bin)) != "new" {
		t.Fatal("not applied")
	}
	st, err = s.Rollback(context.Background())
	if err != nil || st.State != apitypes.UpdateRestarting || restarts != 2 || !mustState(t, p).RollbackRequested {
		t.Fatalf("%+v %v", st, err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []apitypes.UpdateState{apitypes.UpdateChecking, apitypes.UpdateAvailable, apitypes.UpdateDownloading, apitypes.UpdateRestarting, apitypes.UpdateRestarting}
	if strings.Join(statesStr(seen), ",") != strings.Join(statesStr(want), ",") {
		t.Fatalf("status sequence %v, want %v", seen, want)
	}
}

func statesStr(s []apitypes.UpdateState) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = string(v)
	}
	return out
}

func TestServiceDisabledAndFailures(t *testing.T) {
	p := newPaths(t)
	s := NewService(ServiceOptions{Paths: p, Version: "1.0.0"}) // DefaultSource is "off" in tests
	if st := s.Status(); st.State != apitypes.UpdateDisabled || st.Source != model.UpdateSourceOff {
		t.Fatalf("%+v", st)
	}
	if st, err := s.Check(context.Background()); !errors.Is(err, ErrDisabled) || st.State != apitypes.UpdateDisabled || st.Error != "" {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := s.Rollback(context.Background()); !errors.Is(err, ErrNoPrevious) {
		t.Fatal(err)
	}

	// An unsigned release is a failed check with the reason.
	rels := t.TempDir()
	updatetest.Write(t, rels, updatetest.Release{Tag: "v1.1.0", Binary: []byte("x")})
	set := model.UpdateSettings{Source: FileURL(rels), Channel: model.ChannelStable}
	s = NewService(ServiceOptions{Paths: p, Version: "1.0.0", Keys: keys(updatetest.NewKey(t)), Settings: func() model.UpdateSettings { return set }})
	st, err := s.Check(context.Background())
	if !errors.Is(err, ErrUnsigned) || st.State != apitypes.UpdateFailed || !strings.Contains(st.Error, "not signed") {
		t.Fatalf("%+v %v", st, err)
	}
	if st, err := s.Apply(context.Background()); err == nil || st.State != apitypes.UpdateFailed {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestServiceLifecycleMarksHealthy(t *testing.T) {
	p := newPaths(t)
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	s := NewService(ServiceOptions{Paths: p, Version: "1.1.0", HealthyAfter: 10 * time.Millisecond, FirstCheck: time.Hour})
	if s.Name() != "update-checker" {
		t.Fatal(s.Name())
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("double start")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !mustState(t, p).UpdateOK {
		if time.Now().After(deadline) {
			t.Fatal("update-ok not written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatal("second stop", err)
	}
}

func TestJitter(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := jitter(24 * time.Hour)
		if d < 21*time.Hour+36*time.Minute || d > 26*time.Hour+24*time.Minute {
			t.Fatal(d)
		}
	}
	if d := jitter(0); d < 20*time.Hour {
		t.Fatal("zero interval falls back to a day", d)
	}
}

// The -X paths in .goreleaser.yaml must name this package under the current
// module path (they silently do nothing otherwise), and DefaultSource must
// stay "off" for snapshots and before REPO_OWNER is set (PLAN.md §12.5).
func TestGoreleaserLdflagsMatchModule(t *testing.T) {
	gomod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindSubmatch(gomod)
	if m == nil {
		t.Fatal("no module line")
	}
	cfg, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	pkg := string(m[1]) + "/internal/update."
	for _, v := range []string{"DefaultSource", "TrustedKeys"} {
		if !strings.Contains(string(cfg), "-X "+pkg+v+"=") {
			t.Errorf(".goreleaser.yaml does not set %s%s", pkg, v)
		}
	}
	for _, want := range []string{"(not .IsSnapshot)", `envOrDefault "REPO_OWNER" ""`, "{{ else }}off{{ end }}", "artifacts: checksum", "./release/sign", "CGO_ENABLED=0"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf(".goreleaser.yaml lacks %q", want)
		}
	}
	if DefaultSource != model.UpdateSourceOff {
		t.Fatalf("test builds must default to off, got %q", DefaultSource)
	}
}

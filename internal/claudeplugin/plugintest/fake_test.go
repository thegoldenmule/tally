package plugintest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

func TestFakeLifecycle(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	if s, _ := f.Status(ctx); s.Health != claudeplugin.HealthBroken || s.Plugin.Installed {
		t.Fatalf("fresh status %+v", s)
	}
	if r, err := f.Render(ctx); err != nil || !r.Changed || r.Version != f.Version {
		t.Fatalf("render %+v %v", r, err)
	}
	if r, _ := f.Render(ctx); r.Changed {
		t.Fatal("second render reported a change")
	}
	if err := f.Install(ctx); err != nil {
		t.Fatal(err)
	}
	s, _ := f.Status(ctx)
	if s.Health != claudeplugin.HealthOK || s.Plugin.FolderVersion != f.Version || !s.MarketplaceRegistered {
		t.Fatalf("installed status %+v", s)
	}
	f.Version = "0.0.1-test" // daemon updated, not yet re-rendered
	if s, _ := f.Status(ctx); s.Health != claudeplugin.HealthDegraded {
		t.Fatalf("after update %+v", s)
	}
	if err := f.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.Status(ctx); s.Health != claudeplugin.HealthOK {
		t.Fatalf("after repair %+v", s)
	}
	if err := f.SetTranscriptRetention(ctx, 365); err != nil || f.Retention() != 365 {
		t.Fatal("retention")
	}
	if err := f.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.Status(ctx); s.Plugin.Installed {
		t.Fatal("still installed")
	}
	want := []string{"Status", "Render", "Render", "Install", "Status", "Status", "Repair", "Status", "SetTranscriptRetention", "Uninstall", "Status"}
	if got := f.Calls(); !slices.Equal(got, want) {
		t.Fatalf("calls %v", got)
	}
}

func TestFakeErrors(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.CLIFound = false
	if err := f.Install(ctx); !errors.Is(err, claudeplugin.ErrCLINotFound) {
		t.Fatalf("install without CLI: %v", err)
	}
	f.Err = errors.New("boom")
	if _, err := f.Render(ctx); err == nil {
		t.Fatal("Err ignored")
	}
}

// TestStatusJSONKeys pins the snake_case shape of PLAN.md §11.4.
func TestStatusJSONKeys(t *testing.T) {
	f := NewFake()
	_ = f.Install(context.Background())
	s, _ := f.Status(context.Background())
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"claude_cli":`, `"marketplace_registered":`, `"folder_version":`, `"read_from_folder":`, `"error_details":`, `"rendered_version":`, `"daemon_version":`, `"stale_sessions":`, `"policy_blockers":`, `"cleanup_period_days":`, `"health":"ok"`, `"advice":`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("missing %s in %s", k, b)
		}
	}
}

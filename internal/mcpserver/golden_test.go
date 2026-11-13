package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime"
)

var update = flag.Bool("update", false, "rewrite testdata/tools.golden.json")

// goldenTools is the tool contract snapshot (docs/MCP-PLAN.md §10): the
// tools/list result as a client sees it — names, titles, descriptions,
// annotations, _meta and input schemas. A tier or schema change shows up
// as a diff in review. Rewrite with `go test ./internal/mcpserver -run
// TestToolsGolden -update`.
const goldenTools = "testdata/tools.golden.json"

func TestToolsGolden(t *testing.T) {
	t.Parallel()
	cs := session(t, New(Options{Paths: runtime.NewPaths(t.TempDir(), "")}))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(res.Tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *update {
		if err := os.MkdirAll(filepath.Dir(goldenTools), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenTools, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenTools)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
		t.Fatalf("tools/list differs from %s; review the change and rerun with -update\n%s", goldenTools, got)
	}
	for _, tool := range res.Tools {
		if len(tool.Name) > 24 {
			t.Errorf("tool name %q is longer than 24 characters (§3)", tool.Name)
		}
		a := tool.Annotations
		if a == nil || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: openWorldHint must be false", tool.Name)
		}
		if !a.ReadOnlyHint && a.DestructiveHint == nil {
			t.Errorf("%s: a write tool must set destructiveHint explicitly (the MCP default is true)", tool.Name)
		}
	}
}

// TestTierAnnotations pins the annotations of each tier (§5.2).
func TestTierAnnotations(t *testing.T) {
	js := func(ts toolSpec) string {
		b, _ := json.Marshal(ts.tool())
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		delete(m, "inputSchema")
		delete(m, "name")
		b, _ = json.Marshal(m)
		return string(b)
	}
	for _, c := range []struct {
		spec toolSpec
		want string
	}{
		{toolSpec{tier: tierR}, `{"annotations":{"idempotentHint":false,"openWorldHint":false,"readOnlyHint":true}}`},
		{toolSpec{tier: tierU}, `{"annotations":{"destructiveHint":false,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false}}`},
		{toolSpec{tier: tierU, destructive: true}, `{"annotations":{"destructiveHint":true,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false}}`},
		{toolSpec{tier: tierU, idempotent: true}, `{"annotations":{"destructiveHint":false,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":false}}`},
		{toolSpec{tier: tierC}, `{"annotations":{"destructiveHint":false,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false}}`},
		{toolSpec{tier: tierG}, `{"_meta":{"anthropic/requiresUserInteraction":true},"annotations":{"destructiveHint":true,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false}}`},
	} {
		if got := js(c.spec); got != c.want {
			t.Errorf("tier %d: %s\nwant %s", c.spec.tier, got, c.want)
		}
	}
}

package mcpserver

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// TestOffSwitch: a fresh database has mcp.enabled on; with it off every
// tool except status refuses, and turning it back on takes effect within
// the 30 s cache.
func TestOffSwitch(t *testing.T) {
	t.Parallel()
	p := runtime.NewPaths(t.TempDir(), "")
	d := composetest.Start(t, p, nil)
	now := time.Now()
	s := New(Options{Paths: p, Version: composetest.Version})
	s.clock = func() time.Time { return now }
	cs := session(t, s)

	if st := ok[statusOut](t, cs, "status", nil); !st.MCPEnabled {
		t.Fatal("a fresh database must read mcp.enabled true")
	}
	ok[projectsOut](t, cs, "list_projects", nil)

	setMCP := func(on bool) {
		t.Helper()
		if err := d.Client.DoJSON(context.Background(), http.MethodPut, "/api/settings", map[string]any{"mcp": map[string]any{"enabled": on}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	setMCP(false)
	// Within the cache window the old value still holds…
	ok[projectsOut](t, cs, "list_projects", nil)
	// …and after it every tool but status refuses.
	now = now.Add(cacheTTL)
	args := map[string]map[string]any{"test_rule": {"rule_id": "01X", "date": "2026-11-02"}}
	for _, tool := range []string{"get_day", "get_week", "list_projects", "list_rules", "test_rule"} {
		if got := fails(t, cs, tool, args[tool]); got != offText || !strings.Contains(got, "Settings → Integrations") {
			t.Fatalf("%s: %q, want the off text, naming where the switch is", tool, got)
		}
	}
	if st := ok[statusOut](t, cs, "status", nil); st.MCPEnabled {
		t.Fatal("status reports mcp_enabled true while off")
	}
	// status re-reads the setting, which refreshes the gate too.
	setMCP(true)
	if st := ok[statusOut](t, cs, "status", nil); !st.MCPEnabled {
		t.Fatal("status still off")
	}
	ok[rulesOut](t, cs, "list_rules", nil)
}

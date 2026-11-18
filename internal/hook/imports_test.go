package hook

import (
	"os/exec"
	"strings"
	"testing"
)

// TestImportsStayLight enforces PLAN.md §4.3: the fast path must not pull in
// the store, API, calendar or UI packages (or their heavy dependencies),
// whose package init would run on every hook.
func TestImportsStayLight(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	allowed := map[string]bool{
		"github.com/thegoldenmule/tally/internal/hook":             true,
		"github.com/thegoldenmule/tally/internal/spool":            true,
		"github.com/thegoldenmule/tally/internal/runtime/safefile": true,
		"github.com/thegoldenmule/tally/internal/runtime/gitmeta":  true,
		"github.com/thegoldenmule/tally/internal/runtime":          true,
		"github.com/oklog/ulid/v2":                                 true,
	}
	// internal/runtime may use golang.org/x/sys (EnsureDaemon, WP D).
	for _, p := range strings.Fields(string(out)) {
		if !allowed[p] && !strings.HasPrefix(p, "golang.org/x/sys/") {
			t.Errorf("internal/hook depends on %s", p)
		}
	}
}

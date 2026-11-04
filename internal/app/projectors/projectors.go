// Package projectors is the one list of every projector the tally binary
// registers (PLAN.md §5.4). The daemon's composition root and the offline
// CLI commands (`tally rebuild`, `tally purge`, …) both use it, so a rebuild
// covers exactly the projections the daemon maintains.
package projectors

import (
	"github.com/thegoldenmule/tally/internal/claudeplugin/integrationproj"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/builtin"
	calprojector "github.com/thegoldenmule/tally/internal/sources/calendar/projector"
	commitsprojector "github.com/thegoldenmule/tally/internal/sources/git/projector"
)

// All returns a new instance of every projector: WP B's builtin set, then
// the calendar projector (WP F), the Claude integration projector (WP A)
// and the commits projector (WP K).
func All() []projections.Projector {
	return append(builtin.Projectors(), calprojector.New(), integrationproj.New(), commitsprojector.New())
}

// Registry returns a fresh, unfrozen registry holding [All].
func Registry() (*projections.Registry, error) {
	return builtin.Registry(calprojector.New(), integrationproj.New(), commitsprojector.New())
}

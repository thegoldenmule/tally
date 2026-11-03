// Package builtin lists the WP B projectors (PLAN.md §5.4) so the daemon
// and the offline CLI commands register the same set in the same order.
// Projectors owned by other work packages (calendar, commits, integration)
// are added by the composition root.
package builtin

import (
	"tally/internal/projections"
	"tally/internal/projections/catalog"
	"tally/internal/projections/days"
	"tally/internal/projections/entries"
	"tally/internal/projections/repos"
	"tally/internal/projections/rules"
	"tally/internal/projections/sessions"
	"tally/internal/projections/settings"
	"tally/internal/projections/turns"
)

// Projectors returns a new instance of every WP B projector.
func Projectors() []projections.Projector {
	return []projections.Projector{
		sessions.New(), turns.New(), repos.New(), entries.New(), days.New(),
		settings.New(), catalog.New(), rules.New(),
	}
}

// Registry returns a registry holding [Projectors] followed by extra.
func Registry(extra ...projections.Projector) (*projections.Registry, error) {
	r := projections.NewRegistry()
	for _, p := range append(Projectors(), extra...) {
		if err := r.Register(p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

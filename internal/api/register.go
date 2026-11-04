package api

import (
	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/api/sources"
	"github.com/thegoldenmule/tally/internal/api/system"
)

// Deps bundles each slice's dependencies. Slices add fields to their own
// Deps type, so this file only changes when a slice is added.
type Deps struct {
	Days    days.Deps    // WP H0/H: days, entries, gaps, undo/redo
	Catalog catalog.Deps // WP I: approval, weeks, catalog, rules, export
	System  system.Deps  // WP J: integrations, system, settings, events
	Sources sources.Deps // WP K: calendars, repos
	Live    live.Deps    // Phase 3 H0 + WP D: live, SSE stream
}

// Register registers every operation of PLAN.md §9 on api, one function per slice.
func Register(api huma.API, d Deps) {
	days.Register(api, d.Days)
	catalog.Register(api, d.Catalog)
	system.Register(api, d.System)
	sources.Register(api, d.Sources)
	live.Register(api, d.Live)
}

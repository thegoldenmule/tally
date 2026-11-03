// Package calendar is the calendar evidence source (WP F, PLAN.md §7.3).
//
// It fetches ICS URLs (conditional GET through runtime/egress), watches local
// .ics files and queries CalDAV servers, expands recurring events over the
// window [now-21d, now+2d] with the recurrence engine in this package, and
// diffs the result against the calendar projection to emit calendar.event_*
// events. The poller is an app.Service. Subpackage projector holds the
// calendar projection.
//
// The Windows time zone table is generated:
//
//go:generate go run ./internal/genzones -o windowszones_gen.go
package calendar

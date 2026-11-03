// Package model holds the shared domain types of tally (contract C6, PLAN.md §6, §9, §13).
//
// These types cross track boundaries: the engine (WP C) produces a [DayModel]
// from [Inputs] and [Settings]; the projections (WP B) build the inputs; the API
// (C4, WP D/H/I/J/K) serves the same structs as JSON, and the UI (WP E) consumes
// the TypeScript types generated from them. Keep this package free of I/O and of
// imports from other tally packages.
//
// Conventions:
//   - Instants are [time.Time] values in UTC and marshal as RFC 3339 with
//     nanoseconds. Engines and projections must call UTC() before storing them so
//     that JSON output is byte-stable.
//   - Calendar days are [LocalDate] ("2026-11-02"), interpreted in the configured
//     IANA time zone (PLAN.md §6.3).
//   - Durations in settings use [Duration] ("2m", "1h30m"); computed amounts in
//     models are integer seconds, which keeps the engine output deterministic.
//   - An empty ProjectID means "no project yet" (needs_project); IDs are ULIDs
//     unless documented otherwise.
//   - Slices in API models are never nil when marshalled by the engine or the
//     handlers (use empty slices) so the generated TypeScript types can treat
//     them as required arrays.
package model

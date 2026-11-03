// Package migrations embeds the goose SQL migrations of the tally database
// (PLAN.md §5.1, §5.4). sqlc reads the same files as its schema.
//
// Rules for migration files:
//   - 00001_init.sql is the core event store (contract C3). Work packages add
//     <timestamp>_<wp>_<name>.sql files (`goose -dir internal/store/migrations
//     create <wp>_<name> sql`); the integrator renumbers them with `goose fix`
//     into sequential <NNNNN>_<wp>_<name>.sql at merge (Phase 3 made the Phase 2
//     files 00002_f_calendar, 00003_b_projections and 00004_a_integration).
//     Never renumber a migration once a release has shipped it.
//   - Projection tables are created and changed only here; rebuilds delete
//     rows, they never drop tables.
//   - Wrap trigger bodies in `-- +goose StatementBegin` / `-- +goose StatementEnd`.
//   - Keep the files ASCII-only: sqlc v1.31's SQLite rewriter miscounts
//     offsets after multi-byte characters.
package migrations

import "embed"

// FS holds every *.sql migration at its root.
//
//go:embed *.sql
var FS embed.FS

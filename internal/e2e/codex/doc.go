// Package codexe2e holds the Codex activity source's end-to-end test
// (docs/CODEX-PLAN.md §6, docs/handoffs/codex-e2e.md): the composed daemon
// in process, its Codex reader on a scratch copy of the session-file
// fixtures (testdata/fixtures/codex), and assertions made through the real
// HTTP API and the store. It contains only tests, and runs in go test ./...
package codexe2e

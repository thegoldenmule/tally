// Package lifecycle holds the install / update / rollback / uninstall
// run-through (PLAN.md §15.3 Phase 5): the real tally binaries in a fully
// isolated sandbox. It contains only tests, which skip unless
// TALLY_LIFECYCLE=1 (`task lifecycle`), so `go test ./...` stays fast.
// What CI cannot do (real launchd, systemd, Run key, shells, Gatekeeper,
// SmartScreen) is in docs/VM-CHECKLIST.md.
package lifecycle

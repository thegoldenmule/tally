//go:build tally_e2e

package compose

import (
	"os"
	"time"

	"github.com/zalando/go-keyring"
)

// Test hooks of binaries built with the tally_e2e tag (the Phase 3
// real-update test); release builds never have the tag:
//
//   - TALLY_E2E_HEALTHY_AFTER (a Go duration) replaces update.HealthyAfter,
//     so update-ok comes after a second instead of 30;
//   - TALLY_E2E_TAKEOVER_TIMEOUT replaces update.TakeoverTimeout (90 s): a
//     detached takeover child cannot be waited for, so a crashed one is
//     only noticed at the deadline;
//   - TALLY_E2E_CRASH_VERSION=<v> makes the daemon of version v exit 3 right
//     after it appended its start events: a failed start after the
//     migration, which the takeover parent must roll back;
//   - TALLY_E2E_MOCK_KEYRING=1 replaces the OS keyring with go-keyring's
//     in-memory mock, so the Playwright Sources tests (WP K) never write
//     calendar secrets into the developer's real keychain.
func init() {
	if os.Getenv("TALLY_E2E_MOCK_KEYRING") == "1" {
		keyring.MockInit()
	}
	if d, err := time.ParseDuration(os.Getenv("TALLY_E2E_HEALTHY_AFTER")); err == nil && d > 0 {
		e2eHealthyAfter = d
	}
	if d, err := time.ParseDuration(os.Getenv("TALLY_E2E_TAKEOVER_TIMEOUT")); err == nil && d > 0 {
		e2eTakeoverTimeout = d
	}
	e2eAfterStarted = func(version string) {
		if v := os.Getenv("TALLY_E2E_CRASH_VERSION"); v != "" && v == version {
			os.Exit(3)
		}
	}
}

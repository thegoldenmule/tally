package system_test

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/api/system"
)

// TestSettingsResolvedTimezone (WP P5-time): GET /api/settings carries the
// zone the daemon computes days in, so the UI never guesses the browser's
// zone for "system"; it is empty when the system zone is unknown, and PUT
// ignores it when a client sends the document back.
func TestSettingsResolvedTimezone(t *testing.T) {
	e := newEnv(t)
	get := func() system.SettingsBody {
		resp := e.api.Get("/api/settings")
		if resp.Code != 200 {
			t.Fatalf("get: %d %s", resp.Code, resp.Body)
		}
		return decode[system.SettingsBody](t, resp.Body.Bytes())
	}
	for _, c := range []struct{ tz, want string }{{"Europe/London", "Europe/London"}, {":Asia/Kathmandu", "Asia/Kathmandu"}, {"EST+5", ""}} {
		t.Setenv("TZ", c.tz)
		if s := get(); s.Timezone != "system" || s.ResolvedTimezone != c.want {
			t.Errorf("TZ=%s: timezone %q resolved %q, want %q", c.tz, s.Timezone, s.ResolvedTimezone, c.want)
		}
	}
	resp := e.api.Put("/api/settings", map[string]any{"timezone": "Pacific/Kiritimati", "resolved_timezone": "Mars/Olympus"})
	if resp.Code != 200 {
		t.Fatalf("put: %d %s", resp.Code, resp.Body)
	}
	if s := decode[system.SettingsBody](t, resp.Body.Bytes()); s.Timezone != "Pacific/Kiritimati" || s.ResolvedTimezone != "Pacific/Kiritimati" {
		t.Fatalf("after put: %q %q", s.Timezone, s.ResolvedTimezone)
	}
	if s := get(); s.ResolvedTimezone != "Pacific/Kiritimati" {
		t.Fatalf("get after put: %q", s.ResolvedTimezone)
	}
}

package cmd

import (
	"testing"
	"time"
)

func TestParseBeforeUsesTheSettingsZone(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Skip("no tzdata")
	}
	got, err := parseBefore("2026-10-01", tokyo)
	if err != nil || !got.Equal(time.Date(2026, 9, 30, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("date in Tokyo: %v %v", got, err)
	}
	got, err = parseBefore("2026-10-01T00:00:00Z", tokyo)
	if err != nil || !got.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("instant: %v %v", got, err)
	}
	if _, err := parseBefore("", tokyo); err == nil {
		t.Fatal("empty --before accepted")
	}
	if zoneOf("no/such-zone") != time.Local {
		t.Fatal("an unresolvable zone must fall back to OS local")
	}
}

package settings

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

func TestLoadOverlaysDefaults(t *testing.T) {
	h := projtest.New(t, New())
	set := func(k, v string) events.Draft {
		d, err := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: k, Value: json.RawMessage(v)},
			events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h.Append(
		set("grid_minutes", "30"),
		set("grid_minutes", "10"), // latest wins
		set("backups.daily_keep", "3"),
		set("identity.emails", `["me@example.com"]`),
		set("lead_in", `"5m"`),
		set("timezone", `42`),         // wrong type: ignored
		set("future.setting", `true`), // unknown key: kept in the table, ignored by Load
	)
	s, err := Load(context.Background(), h.DB, model.UpdateSourceOff)
	if err != nil {
		t.Fatal(err)
	}
	def := model.DefaultSettings(model.UpdateSourceOff)
	if s.GridMinutes != 10 || s.Backups.DailyKeep != 3 || len(s.Identity.Emails) != 1 || s.Timezone != def.Timezone ||
		s.LeadIn.String() == def.LeadIn.String() || s.PromptRetentionDays != 90 {
		t.Fatalf("settings %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if rows := h.Dump("settings"); len(rows) != 6 {
		t.Fatalf("rows %v", rows)
	}

	// null means "use the default"; out-of-range values are ignored and
	// reported, never applied.
	h.Append(
		set("prompt_retention_days", "30"),
		set("prompt_retention_days", "null"),
		set("grid_minutes", "7"),         // not an allowed grid
		set("backups.daily_keep", "500"), // above the 1-60 range
		set("work_hours", "null"),
	)
	s, ignored, err := LoadReport(context.Background(), h.DB, model.UpdateSourceOff)
	if err != nil {
		t.Fatal(err)
	}
	if s.PromptRetentionDays != 90 || s.GridMinutes != def.GridMinutes || s.Backups.DailyKeep != def.Backups.DailyKeep ||
		len(s.WorkHours.Mon) != 1 {
		t.Fatalf("settings after null/invalid %+v", s)
	}
	want := map[string]bool{"timezone": true, "grid_minutes": true, "backups.daily_keep": true}
	if len(ignored) != len(want) {
		t.Fatalf("ignored %v", ignored)
	}
	for _, k := range ignored {
		if !want[k] {
			t.Fatalf("ignored %v", ignored)
		}
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

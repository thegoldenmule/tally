// Package settings is the settings projector (PLAN.md §5.4): the latest
// value of every settings.changed key, and [Load], which overlays them on
// the Appendix B defaults.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "settings"

// Projector maintains the settings table.
type Projector struct{}

// New returns the settings projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return 1 }

// Handles implements projections.Projector.
func (Projector) Handles() []string { return []string{events.TypeSettingsChanged} }

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"settings"} }

// Apply implements projections.Projector. Keys are stored as given, even
// ones this binary does not know (a newer binary may have written them);
// [Load] ignores unknown keys.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	p, ok := v.(events.SettingsChangedV1)
	if !ok {
		return nil
	}
	if p.Key == "" || !json.Valid(p.Value) {
		return projections.Skip(fmt.Errorf("settings.changed %s: empty key or invalid value", env.ID))
	}
	return projections.Queries(ctx, tx).UpsertSetting(ctx, db.UpsertSettingParams{Key: p.Key, Value: string(p.Value)})
}

// Load returns model.DefaultSettings(updateSource) with every stored key
// applied; see [LoadReport].
func Load(ctx context.Context, q db.DBTX, updateSource string) (model.Settings, error) {
	s, _, err := LoadReport(ctx, q, updateSource)
	return s, err
}

// LoadReport overlays the stored keys (in key order) on
// model.DefaultSettings(updateSource) and returns the result, which always
// passes Settings.Validate when the defaults do. A stored JSON null means
// "use the default" (the key is not applied). Unknown keys are skipped
// silently (a newer binary may have written them). A value that does not
// fit the setting's type, or that makes the settings fail Validate, is
// ignored and its key returned in ignored, so one bad value can neither
// hide the others nor reach the daemon (for example a bad
// prompt_retention_days turning into "purge everything").
func LoadReport(ctx context.Context, q db.DBTX, updateSource string) (s model.Settings, ignored []string, err error) {
	s = model.DefaultSettings(updateSource)
	rows, err := db.New(q).ListSettings(ctx)
	if err != nil {
		return s, nil, err
	}
	for _, r := range rows {
		if !slices.Contains(model.SettingKeys, r.Key) {
			continue
		}
		if strings.TrimSpace(r.Value) == "null" {
			continue
		}
		next, err := apply(s, r.Key, json.RawMessage(r.Value), updateSource)
		if err == nil {
			err = next.Validate()
		}
		if err != nil {
			ignored = append(ignored, r.Key)
			continue
		}
		s = next
	}
	return s, ignored, nil
}

// apply sets dotted key to value in s through its JSON form.
func apply(s model.Settings, key string, value json.RawMessage, updateSource string) (model.Settings, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil {
		return s, err
	}
	var val any
	if err := json.Unmarshal(value, &val); err != nil {
		return s, err
	}
	parts := strings.Split(key, ".")
	m := root
	for _, p := range parts[:len(parts)-1] {
		child, ok := m[p].(map[string]any)
		if !ok {
			child = map[string]any{}
			m[p] = child
		}
		m = child
	}
	m[parts[len(parts)-1]] = val
	if b, err = json.Marshal(root); err != nil {
		return s, err
	}
	// Decode over a fresh copy of the defaults (new slices and maps, so s is
	// never aliased): a null nested inside the value keeps the default.
	out := model.DefaultSettings(updateSource)
	if err := json.Unmarshal(b, &out); err != nil {
		return s, err
	}
	return out, nil
}

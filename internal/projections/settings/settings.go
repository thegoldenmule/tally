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

	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections"
	"tally/internal/projections/pjutil"
	"tally/internal/store/db"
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
	return db.New(tx).UpsertSetting(ctx, db.UpsertSettingParams{Key: p.Key, Value: string(p.Value)})
}

// Load returns model.DefaultSettings(updateSource) with every stored key
// applied. Unknown keys and values that do not fit the setting's type are
// ignored, so one bad value cannot hide the others. The result is not
// validated against ranges; callers that need that call Validate.
func Load(ctx context.Context, q db.DBTX, updateSource string) (model.Settings, error) {
	s := model.DefaultSettings(updateSource)
	rows, err := db.New(q).ListSettings(ctx)
	if err != nil {
		return s, err
	}
	for _, r := range rows {
		if !slices.Contains(model.SettingKeys, r.Key) {
			continue
		}
		if next, err := apply(s, r.Key, json.RawMessage(r.Value)); err == nil {
			s = next
		}
	}
	return s, nil
}

// apply sets dotted key to value in s through its JSON form.
func apply(s model.Settings, key string, value json.RawMessage) (model.Settings, error) {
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
	var out model.Settings
	if err := json.Unmarshal(b, &out); err != nil {
		return s, err
	}
	return out, nil
}

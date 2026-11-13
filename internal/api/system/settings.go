package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/store"
)

// SettingsPatch is the putSettings body: a (partial) settings document in
// the model.Settings shape. Only the keys present change; a key whose value
// is null is reset to its default. Nested keys are given nested
// ({"update": {"channel": "beta"}}); work_hours replaces the days it names.
type SettingsPatch map[string]any

func (h *handlers) getSettings(ctx context.Context, _ *struct{}) (*SettingsOutput, error) {
	if h.d.Settings == nil {
		return nil, apitypes.NotImplemented("getSettings")
	}
	s, err := h.d.Settings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	return &SettingsOutput{Body: settingsBody(s)}, nil
}

// resolvedTimezoneKey is SettingsBody.ResolvedTimezone's JSON name.
const resolvedTimezoneKey = "resolved_timezone"

// putSettings applies a partial settings document atomically: inside one
// store.Command it loads the effective settings, applies the patch, validates
// the result with Settings.Validate (every problem is in the 422) and appends
// one settings.changed per changed key under one correlation id. A null value
// appends a null (the projection reads it as "use the default").
func (h *handlers) putSettings(ctx context.Context, in *SettingsInput) (*SettingsOutput, error) {
	if h.d.Settings == nil || h.d.Store == nil {
		return nil, apitypes.NotImplemented("putSettings")
	}
	patch, err := flattenPatch(in.Body)
	if err != nil {
		return nil, validationError(err)
	}
	corr := ulid.Make().String()
	meta := events.Meta{OccurredAt: h.now().UTC(), Source: events.SourceUser, Actor: events.ActorFrom(ctx), CorrelationID: corr}
	_, err = h.d.Store.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cur, err := settings.Load(ctx, tx.DB(), h.d.UpdateSource)
		if err != nil {
			return nil, err
		}
		def := model.DefaultSettings(h.d.UpdateSource)
		next, err := applyPatch(cur, def, patch)
		if err != nil {
			return nil, validationError(err)
		}
		if err := next.Validate(); err != nil {
			return nil, validationError(err)
		}
		curDoc, err := settingsDoc(cur)
		if err != nil {
			return nil, err
		}
		newDoc, err := settingsDoc(next)
		if err != nil {
			return nil, err
		}
		defDoc, err := settingsDoc(def)
		if err != nil {
			return nil, err
		}
		var drafts []events.Draft
		for _, key := range model.SettingKeys {
			p, present := patch[key]
			if !present {
				continue
			}
			nv, _ := valueAt(newDoc, key)
			ov, _ := valueAt(curDoc, key)
			value := nv
			if p == nil {
				dv, _ := valueAt(defDoc, key)
				if bytes.Equal(ov, dv) {
					continue // already the default
				}
				value = json.RawMessage("null")
			} else if bytes.Equal(nv, ov) {
				continue
			}
			d, err := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: value}, meta)
			if err != nil {
				return nil, err
			}
			drafts = append(drafts, d)
		}
		return drafts, nil
	})
	var se huma.StatusError
	switch {
	case err == nil:
	case errors.As(err, &se):
		return nil, err
	default:
		return nil, huma.Error500InternalServerError("save settings", err)
	}
	next, err := h.d.Settings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	return &SettingsOutput{Body: settingsBody(next)}, nil
}

// flattenPatch maps each dotted setting key present in p to its value (nil
// for null). Unknown keys are an error, except the read-only
// resolved_timezone of GET's response, which is ignored.
func flattenPatch(p SettingsPatch) (map[string]any, error) {
	out := map[string]any{}
	var errs []error
	groups := map[string]bool{}
	for _, k := range model.SettingKeys {
		if g, _, ok := strings.Cut(k, "."); ok {
			groups[g] = true
		}
	}
	for top, v := range p {
		if top == resolvedTimezoneKey {
			continue
		}
		if groups[top] {
			m, ok := v.(map[string]any)
			if !ok {
				errs = append(errs, fmt.Errorf("%s: must be an object of its keys (use null on a single key to reset it)", top))
				continue
			}
			for sub, sv := range m {
				key := top + "." + sub
				if !slices.Contains(model.SettingKeys, key) {
					errs = append(errs, fmt.Errorf("%s: unknown setting", key))
					continue
				}
				out[key] = sv
			}
			continue
		}
		if !slices.Contains(model.SettingKeys, top) {
			errs = append(errs, fmt.Errorf("%s: unknown setting", top))
			continue
		}
		out[top] = v
	}
	return out, errors.Join(errs...)
}

// applyPatch returns cur with the patched keys set (null: the default's value).
func applyPatch(cur, def model.Settings, patch map[string]any) (model.Settings, error) {
	doc, err := settingsDoc(cur)
	if err != nil {
		return cur, err
	}
	defDoc, err := settingsDoc(def)
	if err != nil {
		return cur, err
	}
	for key, v := range patch {
		if v == nil {
			dv, _ := valueAt(defDoc, key)
			if err := json.Unmarshal(dv, &v); err != nil {
				return cur, err
			}
		}
		if key == "work_hours" {
			days, ok := v.(map[string]any)
			if !ok {
				return cur, fmt.Errorf("work_hours: must be an object of weekdays")
			}
			wh, _ := doc["work_hours"].(map[string]any)
			for d, dv := range days {
				wh[d] = dv
			}
			continue
		}
		setPath(doc, key, v)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return cur, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var next model.Settings
	if err := dec.Decode(&next); err != nil {
		return cur, fmt.Errorf("settings: %v", err)
	}
	return next, nil
}

func setPath(doc map[string]any, key string, v any) {
	parts := strings.Split(key, ".")
	m := doc
	for _, p := range parts[:len(parts)-1] {
		child, ok := m[p].(map[string]any)
		if !ok {
			child = map[string]any{}
			m[p] = child
		}
		m = child
	}
	m[parts[len(parts)-1]] = v
}

// validationError is a 422 whose errors list each problem of Validate (an
// errors.Join, one "key: message" per line).
func validationError(err error) error {
	lines := strings.Split(err.Error(), "\n")
	details := make([]error, 0, len(lines))
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			details = append(details, &huma.ErrorDetail{Message: l, Location: "body." + strings.SplitN(l, ":", 2)[0]})
		}
	}
	return huma.NewError(422, "invalid settings", details...)
}

// settingsDoc is s in its JSON form as a generic document.
func settingsDoc(s model.Settings) (map[string]any, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	return doc, json.Unmarshal(b, &doc)
}

// valueAt returns the JSON of dotted key in doc ("update.source" is
// doc["update"]["source"]); maps marshal with sorted keys, so equal values
// give equal bytes.
func valueAt(doc map[string]any, key string) (json.RawMessage, bool) {
	var v any = doc
	for _, part := range strings.Split(key, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[part]; !ok {
			return nil, false
		}
	}
	b, err := json.Marshal(v)
	return b, err == nil
}

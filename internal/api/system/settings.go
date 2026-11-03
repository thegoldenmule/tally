package system

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/oklog/ulid/v2"

	"tally/internal/api/apitypes"
	"tally/internal/events"
	"tally/internal/model"
)

func (h *handlers) getSettings(ctx context.Context, _ *struct{}) (*SettingsOutput, error) {
	if h.d.Settings == nil {
		return nil, apitypes.NotImplemented("getSettings")
	}
	s, err := h.d.Settings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	return &SettingsOutput{Body: s}, nil
}

// putSettings validates the whole settings document (every problem is listed
// in the 422), then appends one settings.changed per key whose value differs
// from the effective settings. Sending a key's default value is how a value
// is reset; a stored null (hand-written events) already means "default".
func (h *handlers) putSettings(ctx context.Context, in *SettingsInput) (*SettingsOutput, error) {
	if h.d.Settings == nil || h.d.Store == nil {
		return nil, apitypes.NotImplemented("putSettings")
	}
	if err := in.Body.Validate(); err != nil {
		return nil, validationError(err)
	}
	cur, err := h.d.Settings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	curDoc, err := settingsDoc(cur)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	newDoc, err := settingsDoc(in.Body)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	corr := ulid.Make().String()
	meta := events.Meta{OccurredAt: h.now().UTC(), Source: events.SourceUser, Actor: events.ActorUser, CorrelationID: corr}
	var drafts []events.Draft
	for _, key := range model.SettingKeys {
		nv, ok := valueAt(newDoc, key)
		if !ok {
			continue
		}
		ov, _ := valueAt(curDoc, key)
		if string(nv) == string(ov) {
			continue
		}
		d, err := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: nv}, meta)
		if err != nil {
			return nil, huma.Error500InternalServerError("settings", err)
		}
		drafts = append(drafts, d)
	}
	if len(drafts) > 0 {
		if _, err := h.d.Store.Append(ctx, drafts); err != nil {
			return nil, huma.Error500InternalServerError("save settings", err)
		}
	}
	next, err := h.d.Settings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("settings", err)
	}
	return &SettingsOutput{Body: next}, nil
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

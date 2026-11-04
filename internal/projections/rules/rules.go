// Package rules is the rules projector (PLAN.md §5.4, §6.4): the current
// mapping rules from the rule:<id> streams. Command handlers are WP I's.
package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "rules"

// Projector maintains the rules table.
type Projector struct{}

// New returns the rules projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return 1 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeRuleCreated, events.TypeRuleUpdated, events.TypeRuleDeleted}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"rules"} }

// Apply implements projections.Projector. The stream id is the rule id
// (the payload's id is overwritten with it); rule.updated replaces the rule
// and rule.deleted removes it.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	id, err := pjutil.StreamID(env, "rule")
	if err != nil {
		return err
	}
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	var r model.Rule
	switch p := v.(type) {
	case events.RuleCreatedV1:
		r = p.Rule
	case events.RuleUpdatedV1:
		r = p.Rule
	case events.RuleDeletedV1:
		return q.DeleteRule(ctx, id)
	default:
		return nil
	}
	r.ID = id
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return q.UpsertRule(ctx, db.UpsertRuleParams{ID: id, Version: env.StreamVersion, Priority: int64(r.Priority),
		Enabled: pjutil.Int(r.Enabled), RuleJson: string(b)})
}

// StreamPrefixes implements projections.StreamVersioner.
func (Projector) StreamPrefixes() []string { return []string{"rule:"} }

// SetStreamVersion implements projections.StreamVersioner.
func (Projector) SetStreamVersion(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	id := strings.TrimPrefix(env.Stream, "rule:")
	return projections.Queries(ctx, tx).SetRuleVersion(ctx, db.SetRuleVersionParams{ID: id, Version: env.StreamVersion})
}

// List returns every rule (enabled or not) in descending priority, then id.
func List(ctx context.Context, q db.DBTX) ([]model.Rule, error) {
	rows, err := db.New(q).ListRules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Rule, 0, len(rows))
	for _, row := range rows {
		var r model.Rule
		if err := json.Unmarshal([]byte(row.RuleJson), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

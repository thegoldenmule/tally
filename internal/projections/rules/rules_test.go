package rules

import (
	"context"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

func TestRules(t *testing.T) {
	h := projtest.New(t, New())
	d := func(id string, v any) events.Draft {
		dr, err := events.NewDraft(events.RuleStream(id), v, events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return dr
	}
	rule := func(prio int, value string) model.Rule {
		return model.Rule{ID: "ignored", Priority: prio, Enabled: true,
			Match: model.RuleMatch{Kind: model.MatchRepo, Value: value}, Then: model.RuleThen{ProjectID: "p"}}
	}
	h.Append(
		d("r1", events.RuleCreatedV1{Rule: rule(100, "a")}),
		d("r2", events.RuleCreatedV1{Rule: rule(200, "b")}),
		d("r3", events.RuleCreatedV1{Rule: rule(50, "c")}),
		d("r1", events.RuleUpdatedV1{Rule: rule(300, "a2")}),
		d("r3", events.RuleDeletedV1{}),
	)
	got, err := List(context.Background(), h.DB)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "r1" || got[0].Match.Value != "a2" || got[0].Priority != 300 || got[1].ID != "r2" {
		t.Fatalf("rules %+v", got)
	}
}

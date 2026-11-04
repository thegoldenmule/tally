package days_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/model"
)

type modeler func(context.Context, model.LocalDate) (model.DayModel, error)

func (f modeler) Day(ctx context.Context, d model.LocalDate) (model.DayModel, error) {
	return f(ctx, d)
}

func TestGetDay(t *testing.T) {
	_, api := humatest.New(t)
	var asked model.LocalDate
	fail := false
	days.Register(api, days.Deps{Model: modeler(func(_ context.Context, d model.LocalDate) (model.DayModel, error) {
		asked = d
		if fail {
			return model.DayModel{}, fmt.Errorf("daymodel: %w", engine.ErrSystemZoneUnknown)
		}
		return model.DayModel{Date: d, Status: model.DayOpen}, nil
	})})

	resp := api.Get("/api/days/2026-11-02")
	if resp.Code != http.StatusOK || asked.String() != "2026-11-02" || !strings.Contains(resp.Body.String(), `"date":"2026-11-02"`) {
		t.Fatalf("ok: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/days/not-a-date"); resp.Code/100 != 4 {
		t.Fatalf("bad date: %d", resp.Code)
	}
	fail = true
	resp = api.Get("/api/days/2026-11-02")
	if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "timezone setting") {
		t.Fatalf("zone unknown: %d %s", resp.Code, resp.Body)
	}
}

func TestGetDayWithoutModelIsStub(t *testing.T) {
	_, api := humatest.New(t)
	days.Register(api, days.Deps{})
	if resp := api.Get("/api/days/2026-11-02"); resp.Code != http.StatusNotImplemented {
		t.Fatalf("stub: %d", resp.Code)
	}
}

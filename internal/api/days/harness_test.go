package days_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	daycmd "github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

// harness is the days slice over a real store with every daemon projector,
// a Chicago time zone and a small catalog.
type harness struct {
	t     *testing.T
	api   humatest.TestAPI
	store *store.DB
	svc   *daycmd.Service

	mu       sync.Mutex
	appended [][]events.Envelope // every commit, from store.Options.OnAppend
}

// takeAppended returns and forgets the commits since the last call.
func (h *harness) takeAppended() [][]events.Envelope {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.appended
	h.appended = nil
	return out
}

const (
	projAcme = "p-acme" // billable by default
	projInt  = "p-internal"
	taskDev  = "t-dev" // in p-acme
	tz       = "America/Chicago"
)

var chicago = mustZone(tz)

func mustZone(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// at is a wall-clock time in Chicago.
func at(date string, hh, mm int) time.Time {
	d := model.MustParseLocalDate(date)
	return time.Date(d.Year, d.Month, d.Day, hh, mm, 0, 0, chicago).UTC()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	h := &harness{t: t}
	d, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true,
		OnAppend: func(envs []events.Envelope) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.appended = append(h.appended, envs)
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	h.store, h.svc = d, &daycmd.Service{Store: d, Read: d.ReadDB()}
	h.append(events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"` + tz + `"`)})
	h.append(events.CatalogStream(projAcme), events.ProjectCreatedV1{Code: "ACME", Name: "Acme", BillableDefault: true})
	h.append(events.CatalogStream(projInt), events.ProjectCreatedV1{Code: "INT", Name: "Internal"})
	h.append(events.CatalogStream(taskDev), events.TaskCreatedV1{ProjectID: projAcme, Code: "DEV", Name: "Development"})
	_, api := humatest.New(t)
	days.Register(api, days.Deps{Model: &daymodel.Builder{DB: d.ReadDB()}, Commands: h.svc})
	h.api = api
	return h
}

func (h *harness) append(stream string, payload any) {
	h.t.Helper()
	d, err := events.NewDraft(stream, payload, events.Meta{Source: events.SourceUser, Actor: events.ActorUser})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.store.Append(context.Background(), []events.Draft{d}); err != nil {
		h.t.Fatal(err)
	}
}

// approve marks date approved the way WP I's command will.
func (h *harness) approve(date string) {
	h.append(events.DayStream(model.MustParseLocalDate(date)), events.DayApprovedV1{EntriesHash: "h", EntryIDs: []string{}})
}

// meeting adds an accepted, busy meeting (a proposal source).
func (h *harness) meeting(key string, start, end time.Time) {
	h.append(events.CalendarStream("cal"), events.CalendarEventUpsertedV1{CalendarOccurrence: model.CalendarOccurrence{
		OccurrenceKey: key, SourceID: "cal", Start: start, End: end, Title: "Planning " + key, Status: model.MeetingConfirmed,
		MyRSVP: model.RSVPAccepted, Transparency: model.Opaque, AttendeeCount: 3, Hash: key,
	}})
}

// call sends a request and checks the status.
func (h *harness) call(want int, method, path string, args ...any) *httptest.ResponseRecorder {
	h.t.Helper()
	var resp *httptest.ResponseRecorder
	switch method {
	case http.MethodPost:
		resp = h.api.Post(path, args...)
	case http.MethodPatch:
		resp = h.api.Patch(path, args...)
	case http.MethodDelete:
		resp = h.api.Delete(path, args...)
	case http.MethodGet:
		resp = h.api.Get(path, args...)
	}
	if resp.Code != want {
		h.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.Code, want, resp.Body)
	}
	return resp
}

// cmd sends a command that must succeed and decodes its result.
func (h *harness) cmd(method, path string, args ...any) apitypes.CommandResult {
	h.t.Helper()
	want := http.StatusOK
	if method == http.MethodPost && (path == "/api/entries" || path == "/api/gaps") {
		want = http.StatusCreated
	}
	var r apitypes.CommandResult
	if err := json.Unmarshal(h.call(want, method, path, args...).Body.Bytes(), &r); err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) day(date string) model.DayModel {
	h.t.Helper()
	var dm model.DayModel
	if err := json.Unmarshal(h.call(http.StatusOK, http.MethodGet, "/api/days/"+date).Body.Bytes(), &dm); err != nil {
		h.t.Fatal(err)
	}
	return dm
}

// create makes one entry on one day and returns it.
func (h *harness) create(start, end time.Time, extra map[string]any) model.Entry {
	h.t.Helper()
	body := map[string]any{"start": start, "end": end}
	for k, v := range extra {
		body[k] = v
	}
	r := h.cmd(http.MethodPost, "/api/entries", body)
	if len(r.Entries) != 1 {
		h.t.Fatalf("create: %+v", r)
	}
	return r.Entries[0]
}

func (h *harness) undo(cid string) apitypes.CommandResult {
	h.t.Helper()
	return h.cmd(http.MethodPost, "/api/undo", map[string]any{"correlation_id": cid})
}

func (h *harness) redo(cid string) apitypes.CommandResult {
	h.t.Helper()
	return h.cmd(http.MethodPost, "/api/redo", map[string]any{"correlation_id": cid})
}

// problem decodes a problem response.
type problemBody struct {
	Status int    `json:"status"`
	Detail string `json:"detail"`
	Errors []struct {
		Message  string `json:"message"`
		Location string `json:"location"`
		Value    any    `json:"value"`
	} `json:"errors"`
}

func decodeProblem(t *testing.T, resp *httptest.ResponseRecorder) problemBody {
	t.Helper()
	var p problemBody
	if err := json.Unmarshal(resp.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p problemBody) has(location string) bool {
	for _, e := range p.Errors {
		if e.Location == location {
			return true
		}
	}
	return false
}

// entriesOf returns the live entries of a day by id.
func (h *harness) entriesOf(date string) map[string]model.Entry {
	out := map[string]model.Entry{}
	for _, e := range h.day(date).Entries {
		out[e.ID] = e
	}
	return out
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

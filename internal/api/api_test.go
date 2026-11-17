package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// planOps is every operation of PLAN.md §9 ("METHOD path"), including the
// calendar PATCH/DELETE and the dismiss/ignore commands added in Phase 1
// (PLAN.md section 9).
var planOps = []string{
	"GET /api/days/{date}",
	"POST /api/entries", "PATCH /api/entries/{id}", "DELETE /api/entries/{id}",
	"POST /api/entries/{id}/split", "POST /api/entries/merge", "POST /api/entries/shift", "POST /api/entries/snap",
	"POST /api/entries/delete", // WP H: batched delete (pre-approved additive contract change)
	"POST /api/days/{date}/accept", "POST /api/days/{date}/approve", "POST /api/days/{date}/reopen",
	"POST /api/days/{date}/dismiss", "POST /api/days/{date}/undismiss",
	"POST /api/days/{date}/conflicts/{id}/ignore", "POST /api/days/{date}/conflicts/{id}/unignore", "POST /api/days/{date}/conflicts/{id}/resolve",
	"POST /api/gaps", "DELETE /api/gaps/{gap_id}",
	"POST /api/undo", "POST /api/redo",
	"GET /api/weeks/{isoWeek}",
	"GET /api/clients", "POST /api/clients", "GET /api/clients/{id}", "PATCH /api/clients/{id}", "DELETE /api/clients/{id}",
	"GET /api/projects", "POST /api/projects", "GET /api/projects/{id}", "PATCH /api/projects/{id}", "DELETE /api/projects/{id}",
	"GET /api/tasks", "POST /api/tasks", "GET /api/tasks/{id}", "PATCH /api/tasks/{id}", "DELETE /api/tasks/{id}",
	"POST /api/clients/{id}/unarchive", "POST /api/projects/{id}/unarchive", "POST /api/tasks/{id}/unarchive", // CCR MCP-2
	"GET /api/rules", "POST /api/rules", "GET /api/rules/{id}", "PATCH /api/rules/{id}", "DELETE /api/rules/{id}", "POST /api/rules/{id}/test",
	"GET /api/live",
	"GET /api/settings", "PUT /api/settings",
	"GET /api/calendars", "POST /api/calendars", "POST /api/calendars/{id}/sync", "POST /api/calendars/test",
	"PATCH /api/calendars/{id}", "DELETE /api/calendars/{id}",
	"GET /api/repos", "PATCH /api/repos/{id}",
	"GET /api/integrations/claude", "POST /api/integrations/claude/install", "POST /api/integrations/claude/repair",
	"POST /api/integrations/claude/uninstall", "POST /api/integrations/claude/retention",
	"GET /api/integrations/codex", "POST /api/integrations/codex/mcp", // CODEX-PLAN.md §3.6, wp/codex-surface
	"GET /api/system", "POST /api/system/update/check", "POST /api/system/update/apply", "POST /api/system/update/rollback",
	"POST /api/system/rebuild", "POST /api/system/purge", "POST /api/system/backup",
	"GET /api/events", "GET /api/system/doctor", // doctor: WP J, additive
	"POST /api/export",
	"GET /api/stream",
}

func TestEveryPlanOperationIsRegistered(t *testing.T) {
	a := New(http.NewServeMux(), Deps{})
	var got []string
	ids := map[string]bool{}
	for path, item := range a.OpenAPI().Paths {
		for method, op := range map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PUT": item.Put, "PATCH": item.Patch, "DELETE": item.Delete} {
			if op == nil {
				continue
			}
			got = append(got, method+" "+path)
			if ids[op.OperationID] {
				t.Errorf("duplicate operationId %s", op.OperationID)
			}
			ids[op.OperationID] = true
			if op.Summary == "" || len(op.Tags) != 1 {
				t.Errorf("%s %s needs a summary and exactly one slice tag", method, path)
			}
		}
	}
	want := slices.Clone(planOps)
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("operations differ\n got %v\nwant %v", got, want)
	}
}

func TestStubsReturn501(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, Deps{})
	cases := []struct{ method, path, body string }{
		{"GET", "/api/days/2026-11-02", ""},
		{"POST", "/api/entries", `{"start":"2026-11-02T15:00:00Z","end":"2026-11-02T16:00:00Z"}`},
		{"POST", "/api/gaps", `{"date":"2026-11-02","start":"2026-11-02T18:00:00Z","end":"2026-11-02T18:30:00Z","kind":"break"}`},
		{"GET", "/api/weeks/2026-W45", ""},
		{"GET", "/api/settings", ""},
		{"GET", "/api/integrations/claude", ""},
		{"GET", "/api/repos", ""},
		{"GET", "/api/live", ""},
		{"GET", "/api/events?after_seq=0&limit=10", ""},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if c.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	// Validation runs before the stub: a malformed date is a client error.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/days/2026-02-30", nil))
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Errorf("bad date = %d", rec.Code)
	}
}

func TestStreamIsServerSentEvents(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, Deps{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/stream", nil))
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" || !strings.Contains(rec.Body.String(), "event: toast") {
		t.Fatalf("content type %q body %q", ct, rec.Body.String())
	}
}

func TestSpecIsDeterministicAndLocal(t *testing.T) {
	a, err := SpecYAML()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := SpecYAML()
	if !bytes.Equal(a, b) {
		t.Fatal("spec output is not deterministic")
	}
	s := string(a)
	if !strings.Contains(s, "\nopenapi: 3.1.0\n") {
		t.Fatal("not an OpenAPI 3.1 document")
	}
	if strings.Contains(s, "$schema") {
		t.Fatal("responses must not carry $schema links")
	}
	mux := http.NewServeMux()
	New(mux, Deps{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/docs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("docs UI (CDN assets) must be disabled, got %d", rec.Code)
	}
}

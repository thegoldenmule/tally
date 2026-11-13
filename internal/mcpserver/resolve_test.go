package mcpserver

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestResolve covers project and task resolution against the
// meeting-overlap catalog: id or code, case-insensitive, active only,
// with candidates in every error.
func TestResolve(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server("v")
	ctx := context.Background()

	for _, in := range []string{"prj-acme-api", "PRJ-ACME-API", "ACME-API", "acme-api", " Acme-Api "} {
		p, err := s.resolveProject(ctx, in)
		if err != nil || p.ID != "prj-acme-api" {
			t.Fatalf("project %q: %+v %v", in, p, err)
		}
	}
	p, _ := s.resolveProject(ctx, "acme-api")
	for _, in := range []string{"DEV", "dev", "tsk-acme-api-dev"} {
		task, err := s.resolveTask(ctx, p, in)
		if err != nil || task.ID != "tsk-acme-api-dev" {
			t.Fatalf("task %q: %+v %v", in, task, err)
		}
	}

	_, err := s.resolveProject(ctx, "nope")
	if err == nil || !contains(err.Error(), `no active project has the id or code "nope"`, "- id prj-acme-api, code ACME-API, name \"Acme API\", client ACME (Acme Corp)",
		"code INT-MTG") {
		t.Fatalf("unknown project: %v", err)
	}
	_, err = s.resolveTask(ctx, p, "STANDUP") // a task of another project
	if err == nil || !contains(err.Error(), "project ACME-API has no active task", "- id tsk-acme-api-dev, code DEV") {
		t.Fatalf("task of another project: %v", err)
	}
	web, _ := s.resolveProject(ctx, "ACME-WEB")
	if _, err := s.resolveTask(ctx, web, "DEV"); err == nil || !strings.Contains(err.Error(), "has no active tasks") {
		t.Fatalf("project without tasks: %v", err)
	}
	if _, err := s.resolveProject(ctx, " "); err == nil {
		t.Fatal("empty project resolved")
	}

	// A project created after the catalog was cached is found (the miss
	// reloads once), and a code equal to another project's id is ambiguous.
	c := f.d.Client
	if err := c.DoJSON(ctx, http.MethodPost, "/api/projects", map[string]any{"code": "NEW-1", "name": "New"}, nil); err != nil {
		t.Fatal(err)
	}
	if p, err := s.resolveProject(ctx, "new-1"); err != nil || p.Name != "New" {
		t.Fatalf("new project: %+v %v", p, err)
	}
	if err := c.DoJSON(ctx, http.MethodPost, "/api/projects", map[string]any{"code": "prj-internal", "name": "Clash"}, nil); err != nil {
		t.Fatal(err)
	}
	s.catalogCache.reset() // a cached unique hit stays valid for up to 30 s
	_, err = s.resolveProject(ctx, "PRJ-INTERNAL")
	if err == nil || !contains(err.Error(), `project "PRJ-INTERNAL" is ambiguous`, "code INT-MTG", `name "Clash", client none`) {
		t.Fatalf("ambiguous: %v", err)
	}

	// Archived projects are not candidates.
	if err := c.Do(ctx, http.MethodDelete, "/api/projects/prj-acme-web", nil); err != nil {
		t.Fatal(err)
	}
	s.catalogCache.reset()
	if _, err := s.resolveProject(ctx, "ACME-WEB"); err == nil || strings.Contains(err.Error(), "ACME-WEB,") {
		t.Fatalf("archived project: %v", err)
	}
}

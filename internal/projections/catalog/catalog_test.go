package catalog

import (
	"context"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

func TestCatalogPatches(t *testing.T) {
	h := projtest.New(t, New())
	d := func(id string, v any) events.Draft {
		dr, err := events.NewDraft(events.CatalogStream(id), v, events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return dr
	}
	name, empty := "Acme Corp", map[string]string{}
	refs := map[string]string{"bizinta": "42"}
	yes, clientless := true, ""
	h.Append(
		d("cli", events.ClientCreatedV1{Code: "ACME", Name: "Acme", ExternalRefs: refs}),
		d("cli", events.ClientUpdatedV1{Name: &name}),
		d("prj", events.ProjectCreatedV1{ClientID: "cli", Code: "API", Name: "API", ExternalRefs: refs}),
		d("prj", events.ProjectUpdatedV1{ExternalRefs: &empty, BillableDefault: &yes, ClientID: &clientless}),
		d("tsk", events.TaskCreatedV1{ProjectID: "prj", Code: "DEV", Name: "Dev"}),
		d("tsk", events.TaskArchivedV1{}),
		d("ghost", events.ClientUpdatedV1{Name: &name}), // never created: ignored
	)
	c, err := Load(context.Background(), h.DB)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Clients) != 1 || c.Clients[0].Name != "Acme Corp" || c.Clients[0].Code != "ACME" || c.Clients[0].ExternalRefs["bizinta"] != "42" {
		t.Fatalf("clients %+v", c.Clients)
	}
	if p := c.Projects[0]; len(p.ExternalRefs) != 0 || p.ExternalRefs == nil || !p.BillableDefault || p.ClientID != "" || p.Name != "API" {
		t.Fatalf("project %+v", p)
	}
	if tk := c.Tasks[0]; !tk.Archived || tk.ProjectID != "prj" || tk.ExternalRefs == nil {
		t.Fatalf("task %+v", tk)
	}
}

// TestUnarchive: an *.unarchived event clears only its own item's flag and
// keeps every other field; one for an unknown id is ignored.
func TestUnarchive(t *testing.T) {
	h := projtest.New(t, New())
	d := func(id string, v any) events.Draft {
		dr, err := events.NewDraft(events.CatalogStream(id), v, events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return dr
	}
	refs := map[string]string{"bizinta": "42"}
	h.Append(
		d("cli", events.ClientCreatedV1{Code: "ACME", Name: "Acme", ExternalRefs: refs}),
		d("prj", events.ProjectCreatedV1{ClientID: "cli", Code: "API", Name: "API", BillableDefault: true}),
		d("tsk", events.TaskCreatedV1{ProjectID: "prj", Code: "DEV", Name: "Dev"}),
		d("cli", events.ClientArchivedV1{}),
		d("prj", events.ProjectArchivedV1{}),
		d("tsk", events.TaskArchivedV1{}),
		d("cli", events.ClientUnarchivedV1{}),
		d("prj", events.ProjectUnarchivedV1{}),
		d("prj", events.ProjectUnarchivedV1{}), // twice: still active
		d("ghost", events.TaskUnarchivedV1{}),  // never created: ignored
	)
	c, err := Load(context.Background(), h.DB)
	if err != nil {
		t.Fatal(err)
	}
	if cl := c.Clients[0]; cl.Archived || cl.Code != "ACME" || cl.ExternalRefs["bizinta"] != "42" {
		t.Fatalf("client %+v", cl)
	}
	if p := c.Projects[0]; p.Archived || p.ClientID != "cli" || !p.BillableDefault {
		t.Fatalf("project %+v", p)
	}
	if tk := c.Tasks[0]; !tk.Archived || len(c.Tasks) != 1 {
		t.Fatalf("task %+v (the project's unarchive must not cascade)", c.Tasks)
	}
}

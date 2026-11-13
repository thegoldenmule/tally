// Package catalog is the catalog projector (PLAN.md §5.4): clients,
// projects and tasks from the catalog:<id> streams. Command handlers are WP
// I's; this package only projects and reads.
package catalog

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
const Name = "catalog"

// Projector maintains the clients, projects and tasks tables.
type Projector struct{}

// New returns the catalog projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector. Version 2 handles the
// *.unarchived events (CCR MCP-2): the bump rebuilds the catalog once, so
// an unarchive that an older binary skipped after a rollback is applied when
// this binary runs again.
func (Projector) SchemaVersion() int { return 2 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{
		events.TypeClientCreated, events.TypeClientUpdated, events.TypeClientArchived, events.TypeClientUnarchived,
		events.TypeProjectCreated, events.TypeProjectUpdated, events.TypeProjectArchived, events.TypeProjectUnarchived,
		events.TypeTaskCreated, events.TypeTaskUpdated, events.TypeTaskArchived, events.TypeTaskUnarchived,
	}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"clients", "projects", "tasks"} }

// Apply implements projections.Projector. Patches follow the *UpdatedV1
// semantics: nil fields are unchanged, a present external_refs replaces the
// whole map. Archive and unarchive set and clear the item's own flag only:
// nothing cascades to a client's projects or a project's tasks. An update,
// archive or unarchive of an id that was never created is ignored.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	id, err := pjutil.StreamID(env, "catalog")
	if err != nil {
		return err
	}
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	ver := env.StreamVersion
	switch p := v.(type) {
	case events.ClientCreatedV1:
		return q.UpsertClient(ctx, db.UpsertClientParams{ID: id, Version: ver, Code: p.Code, Name: p.Name,
			BillableDefault: pjutil.Int(p.BillableDefault), ExternalRefsJson: refs(p.ExternalRefs)})
	case events.ClientUpdatedV1, events.ClientArchivedV1, events.ClientUnarchivedV1:
		c, err := q.GetClient(ctx, id)
		if pjutil.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		c.Version = ver
		if u, ok := p.(events.ClientUpdatedV1); ok {
			patch(&c.Code, u.Code)
			patch(&c.Name, u.Name)
			patchBool(&c.BillableDefault, u.BillableDefault)
			patchRefs(&c.ExternalRefsJson, u.ExternalRefs)
		} else {
			c.Archived = archivedFlag(p)
		}
		return q.UpsertClient(ctx, db.UpsertClientParams(c))
	case events.ProjectCreatedV1:
		return q.UpsertProject(ctx, db.UpsertProjectParams{ID: id, Version: ver, ClientID: p.ClientID, Code: p.Code,
			Name: p.Name, BillableDefault: pjutil.Int(p.BillableDefault), ExternalRefsJson: refs(p.ExternalRefs)})
	case events.ProjectUpdatedV1, events.ProjectArchivedV1, events.ProjectUnarchivedV1:
		r, err := q.GetProject(ctx, id)
		if pjutil.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		r.Version = ver
		if u, ok := p.(events.ProjectUpdatedV1); ok {
			patch(&r.ClientID, u.ClientID)
			patch(&r.Code, u.Code)
			patch(&r.Name, u.Name)
			patchBool(&r.BillableDefault, u.BillableDefault)
			patchRefs(&r.ExternalRefsJson, u.ExternalRefs)
		} else {
			r.Archived = archivedFlag(p)
		}
		return q.UpsertProject(ctx, db.UpsertProjectParams(r))
	case events.TaskCreatedV1:
		return q.UpsertTask(ctx, db.UpsertTaskParams{ID: id, Version: ver, ProjectID: p.ProjectID, Code: p.Code,
			Name: p.Name, BillableDefault: pjutil.Int(p.BillableDefault), ExternalRefsJson: refs(p.ExternalRefs)})
	case events.TaskUpdatedV1, events.TaskArchivedV1, events.TaskUnarchivedV1:
		r, err := q.GetTask(ctx, id)
		if pjutil.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		r.Version = ver
		if u, ok := p.(events.TaskUpdatedV1); ok {
			patch(&r.ProjectID, u.ProjectID)
			patch(&r.Code, u.Code)
			patch(&r.Name, u.Name)
			patchBool(&r.BillableDefault, u.BillableDefault)
			patchRefs(&r.ExternalRefsJson, u.ExternalRefs)
		} else {
			r.Archived = archivedFlag(p)
		}
		return q.UpsertTask(ctx, db.UpsertTaskParams(r))
	}
	return nil
}

// StreamPrefixes implements projections.StreamVersioner.
func (Projector) StreamPrefixes() []string { return []string{"catalog:"} }

// SetStreamVersion implements projections.StreamVersioner: whichever
// client, project or task owns the stream follows every event on it.
func (Projector) SetStreamVersion(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	id := strings.TrimPrefix(env.Stream, "catalog:")
	q := projections.Queries(ctx, tx)
	if err := q.SetClientVersion(ctx, db.SetClientVersionParams{ID: id, Version: env.StreamVersion}); err != nil {
		return err
	}
	if err := q.SetProjectVersion(ctx, db.SetProjectVersionParams{ID: id, Version: env.StreamVersion}); err != nil {
		return err
	}
	return q.SetTaskVersion(ctx, db.SetTaskVersionParams{ID: id, Version: env.StreamVersion})
}

// archivedFlag is the archived column after an *ArchivedV1 (1) or an
// *UnarchivedV1 (0) event.
func archivedFlag(v any) int64 {
	switch v.(type) {
	case events.ClientUnarchivedV1, events.ProjectUnarchivedV1, events.TaskUnarchivedV1:
		return 0
	}
	return 1
}

func refs(m map[string]string) string {
	if m == nil {
		return "{}"
	}
	return pjutil.JSON(m, "{}")
}

func patch(dst *string, v *string) {
	if v != nil {
		*dst = *v
	}
}

func patchBool(dst *int64, v *bool) {
	if v != nil {
		*dst = pjutil.Int(*v)
	}
}

func patchRefs(dst *string, v *map[string]string) {
	if v != nil {
		*dst = refs(*v)
	}
}

func parseRefs(s string) (map[string]string, error) {
	m := map[string]string{}
	if strings.TrimSpace(s) == "" {
		return m, nil
	}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]string{}
	}
	return m, nil
}

// Load returns the whole catalog, archived items included (old entries
// still reference them), ordered by code.
func Load(ctx context.Context, q db.DBTX) (model.Catalog, error) {
	qs := db.New(q)
	out := model.Catalog{Clients: []model.Client{}, Projects: []model.Project{}, Tasks: []model.Task{}}
	clients, err := qs.ListClients(ctx)
	if err != nil {
		return out, err
	}
	for _, c := range clients {
		r, err := parseRefs(c.ExternalRefsJson)
		if err != nil {
			return out, err
		}
		out.Clients = append(out.Clients, model.Client{ID: c.ID, Code: c.Code, Name: c.Name,
			BillableDefault: pjutil.Bool(c.BillableDefault), ExternalRefs: r, Archived: pjutil.Bool(c.Archived)})
	}
	projects, err := qs.ListProjects(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		r, err := parseRefs(p.ExternalRefsJson)
		if err != nil {
			return out, err
		}
		out.Projects = append(out.Projects, model.Project{ID: p.ID, ClientID: p.ClientID, Code: p.Code, Name: p.Name,
			BillableDefault: pjutil.Bool(p.BillableDefault), ExternalRefs: r, Archived: pjutil.Bool(p.Archived)})
	}
	tasks, err := qs.ListTasks(ctx)
	if err != nil {
		return out, err
	}
	for _, t := range tasks {
		r, err := parseRefs(t.ExternalRefsJson)
		if err != nil {
			return out, err
		}
		out.Tasks = append(out.Tasks, model.Task{ID: t.ID, ProjectID: t.ProjectID, Code: t.Code, Name: t.Name,
			BillableDefault: pjutil.Bool(t.BillableDefault), ExternalRefs: r, Archived: pjutil.Bool(t.Archived)})
	}
	return out, nil
}

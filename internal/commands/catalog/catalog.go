package catalog

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	pcatalog "github.com/thegoldenmule/tally/internal/projections/catalog"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Catalog returns the catalog, without archived items unless
// includeArchived.
func (s *Service) Catalog(ctx context.Context, includeArchived bool) (model.Catalog, error) {
	c, err := pcatalog.Load(ctx, s.DB)
	if err != nil {
		return c, err
	}
	if includeArchived {
		return c, nil
	}
	out := model.Catalog{Clients: []model.Client{}, Projects: []model.Project{}, Tasks: []model.Task{}}
	for _, x := range c.Clients {
		if !x.Archived {
			out.Clients = append(out.Clients, x)
		}
	}
	for _, x := range c.Projects {
		if !x.Archived {
			out.Projects = append(out.Projects, x)
		}
	}
	for _, x := range c.Tasks {
		if !x.Archived {
			out.Tasks = append(out.Tasks, x)
		}
	}
	return out, nil
}

func sameCode(a, b string) bool { return strings.EqualFold(a, b) }

// GetClient returns one client (archived included).
func (s *Service) GetClient(ctx context.Context, id string) (model.Client, error) {
	c, err := pcatalog.Load(ctx, s.DB)
	if err != nil {
		return model.Client{}, err
	}
	for _, x := range c.Clients {
		if x.ID == id {
			return x, nil
		}
	}
	return model.Client{}, notFound("client %s not found", id)
}

// GetProject returns one project (archived included).
func (s *Service) GetProject(ctx context.Context, id string) (model.Project, error) {
	c, err := pcatalog.Load(ctx, s.DB)
	if err != nil {
		return model.Project{}, err
	}
	for _, x := range c.Projects {
		if x.ID == id {
			return x, nil
		}
	}
	return model.Project{}, notFound("project %s not found", id)
}

// GetTask returns one task (archived included).
func (s *Service) GetTask(ctx context.Context, id string) (model.Task, error) {
	c, err := pcatalog.Load(ctx, s.DB)
	if err != nil {
		return model.Task{}, err
	}
	for _, x := range c.Tasks {
		if x.ID == id {
			return x, nil
		}
	}
	return model.Task{}, notFound("task %s not found", id)
}

func findClient(c model.Catalog, id string) (model.Client, bool) {
	for _, x := range c.Clients {
		if x.ID == id {
			return x, true
		}
	}
	return model.Client{}, false
}

func findProject(c model.Catalog, id string) (model.Project, bool) {
	for _, x := range c.Projects {
		if x.ID == id {
			return x, true
		}
	}
	return model.Project{}, false
}

func findTask(c model.Catalog, id string) (model.Task, bool) {
	for _, x := range c.Tasks {
		if x.ID == id {
			return x, true
		}
	}
	return model.Task{}, false
}

// CreateClient creates a client. Codes are unique among active clients,
// ignoring case.
func (s *Service) CreateClient(ctx context.Context, in events.ClientCreatedV1) (model.Client, error) {
	var err error
	if in.Code, err = required("code", in.Code); err != nil {
		return model.Client{}, err
	}
	if in.Name, err = required("name", in.Name); err != nil {
		return model.Client{}, err
	}
	if in.ExternalRefs, err = cleanRefs(in.ExternalRefs); err != nil {
		return model.Client{}, err
	}
	id := newID()
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		for _, x := range cat.Clients {
			if !x.Archived && sameCode(x.Code, in.Code) {
				return nil, conflict("a client with code %q already exists", x.Code)
			}
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectNew, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Client{}, err
	}
	return s.GetClient(ctx, id)
}

// PatchClient patches a client; nil fields are unchanged and a present
// external_refs replaces the whole map. A patch that changes nothing
// appends nothing.
func (s *Service) PatchClient(ctx context.Context, id string, in events.ClientUpdatedV1, expected *int64) (model.Client, error) {
	var err error
	if in.Code != nil {
		v, err := required("code", *in.Code)
		if err != nil {
			return model.Client{}, err
		}
		in.Code = &v
	}
	if in.Name != nil {
		v, err := required("name", *in.Name)
		if err != nil {
			return model.Client{}, err
		}
		in.Name = &v
	}
	if in.ExternalRefs != nil {
		m, err := cleanRefs(*in.ExternalRefs)
		if err != nil {
			return model.Client{}, err
		}
		if m == nil {
			m = map[string]string{}
		}
		in.ExternalRefs = &m
	}
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findClient(cat, id)
		if !ok {
			return nil, notFound("client %s not found", id)
		}
		if err := checkVersion(ctx, tx, "client", id, expected); err != nil {
			return nil, err
		}
		if in.Code != nil {
			for _, x := range cat.Clients {
				if x.ID != id && !x.Archived && sameCode(x.Code, *in.Code) {
					return nil, conflict("a client with code %q already exists", x.Code)
				}
			}
		}
		if clientUnchanged(cur, in) {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Client{}, err
	}
	return s.GetClient(ctx, id)
}

func clientUnchanged(c model.Client, p events.ClientUpdatedV1) bool {
	return (p.Code == nil || *p.Code == c.Code) && (p.Name == nil || *p.Name == c.Name) &&
		(p.BillableDefault == nil || *p.BillableDefault == c.BillableDefault) &&
		(p.ExternalRefs == nil || sameRefs(*p.ExternalRefs, c.ExternalRefs))
}

func sameRefs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// ArchiveClient archives a client (archiving twice is a no-op).
func (s *Service) ArchiveClient(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findClient(cat, id)
		if !ok {
			return nil, notFound("client %s not found", id)
		}
		if cur.Archived {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.ClientArchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// CreateProject creates a project. Codes are unique among the active
// projects of one client.
func (s *Service) CreateProject(ctx context.Context, in events.ProjectCreatedV1) (model.Project, error) {
	var err error
	if in.Code, err = required("code", in.Code); err != nil {
		return model.Project{}, err
	}
	if in.Name, err = required("name", in.Name); err != nil {
		return model.Project{}, err
	}
	if in.ExternalRefs, err = cleanRefs(in.ExternalRefs); err != nil {
		return model.Project{}, err
	}
	id := newID()
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		if in.ClientID != "" {
			c, ok := findClient(cat, in.ClientID)
			if !ok {
				return nil, invalid("client %s does not exist", in.ClientID)
			}
			if c.Archived {
				return nil, invalid("client %s is archived", c.Code)
			}
		}
		if err := projectCodeFree(cat, "", in.ClientID, in.Code); err != nil {
			return nil, err
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectNew, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Project{}, err
	}
	return s.GetProject(ctx, id)
}

func projectCodeFree(cat model.Catalog, self, clientID, code string) error {
	for _, x := range cat.Projects {
		if x.ID != self && !x.Archived && x.ClientID == clientID && sameCode(x.Code, code) {
			return conflict("a project with code %q already exists for this client", x.Code)
		}
	}
	return nil
}

// PatchProject patches a project (see [Service.PatchClient]). An empty
// client_id detaches the project from its client.
func (s *Service) PatchProject(ctx context.Context, id string, in events.ProjectUpdatedV1, expected *int64) (model.Project, error) {
	if in.Code != nil {
		v, err := required("code", *in.Code)
		if err != nil {
			return model.Project{}, err
		}
		in.Code = &v
	}
	if in.Name != nil {
		v, err := required("name", *in.Name)
		if err != nil {
			return model.Project{}, err
		}
		in.Name = &v
	}
	if in.ExternalRefs != nil {
		m, err := cleanRefs(*in.ExternalRefs)
		if err != nil {
			return model.Project{}, err
		}
		if m == nil {
			m = map[string]string{}
		}
		in.ExternalRefs = &m
	}
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findProject(cat, id)
		if !ok {
			return nil, notFound("project %s not found", id)
		}
		if err := checkVersion(ctx, tx, "project", id, expected); err != nil {
			return nil, err
		}
		clientID, code := cur.ClientID, cur.Code
		if in.ClientID != nil {
			clientID = *in.ClientID
			if clientID != "" {
				c, ok := findClient(cat, clientID)
				if !ok {
					return nil, invalid("client %s does not exist", clientID)
				}
				// Moving to an archived client is refused as on create; keeping
				// the current client (archived or not) is fine.
				if c.Archived && clientID != cur.ClientID {
					return nil, invalid("client %s is archived", c.Code)
				}
			}
		}
		if in.Code != nil {
			code = *in.Code
		}
		if (in.ClientID != nil || in.Code != nil) && !cur.Archived {
			if err := projectCodeFree(cat, id, clientID, code); err != nil {
				return nil, err
			}
		}
		if projectUnchanged(cur, in) {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Project{}, err
	}
	return s.GetProject(ctx, id)
}

func projectUnchanged(c model.Project, p events.ProjectUpdatedV1) bool {
	return (p.ClientID == nil || *p.ClientID == c.ClientID) && (p.Code == nil || *p.Code == c.Code) &&
		(p.Name == nil || *p.Name == c.Name) && (p.BillableDefault == nil || *p.BillableDefault == c.BillableDefault) &&
		(p.ExternalRefs == nil || sameRefs(*p.ExternalRefs, c.ExternalRefs))
}

// ArchiveProject archives a project; its tasks stay (old entries use them).
func (s *Service) ArchiveProject(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findProject(cat, id)
		if !ok {
			return nil, notFound("project %s not found", id)
		}
		if cur.Archived {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.ProjectArchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// CreateTask creates a task in an active project. Codes are unique among the
// active tasks of one project.
func (s *Service) CreateTask(ctx context.Context, in events.TaskCreatedV1) (model.Task, error) {
	var err error
	if in.Code, err = required("code", in.Code); err != nil {
		return model.Task{}, err
	}
	if in.Name, err = required("name", in.Name); err != nil {
		return model.Task{}, err
	}
	if in.ExternalRefs, err = cleanRefs(in.ExternalRefs); err != nil {
		return model.Task{}, err
	}
	id := newID()
	_, err = s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		p, ok := findProject(cat, in.ProjectID)
		if !ok {
			return nil, invalid("project %s does not exist", in.ProjectID)
		}
		if p.Archived {
			return nil, invalid("project %s is archived", p.Code)
		}
		if err := taskCodeFree(cat, "", in.ProjectID, in.Code); err != nil {
			return nil, err
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectNew, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Task{}, err
	}
	return s.GetTask(ctx, id)
}

func taskCodeFree(cat model.Catalog, self, projectID, code string) error {
	for _, x := range cat.Tasks {
		if x.ID != self && !x.Archived && x.ProjectID == projectID && sameCode(x.Code, code) {
			return conflict("a task with code %q already exists in this project", x.Code)
		}
	}
	return nil
}

// PatchTask patches a task (see [Service.PatchClient]).
func (s *Service) PatchTask(ctx context.Context, id string, in events.TaskUpdatedV1, expected *int64) (model.Task, error) {
	if in.Code != nil {
		v, err := required("code", *in.Code)
		if err != nil {
			return model.Task{}, err
		}
		in.Code = &v
	}
	if in.Name != nil {
		v, err := required("name", *in.Name)
		if err != nil {
			return model.Task{}, err
		}
		in.Name = &v
	}
	if in.ExternalRefs != nil {
		m, err := cleanRefs(*in.ExternalRefs)
		if err != nil {
			return model.Task{}, err
		}
		if m == nil {
			m = map[string]string{}
		}
		in.ExternalRefs = &m
	}
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findTask(cat, id)
		if !ok {
			return nil, notFound("task %s not found", id)
		}
		if err := checkVersion(ctx, tx, "task", id, expected); err != nil {
			return nil, err
		}
		projectID, code := cur.ProjectID, cur.Code
		if in.ProjectID != nil {
			projectID = *in.ProjectID
			p, ok := findProject(cat, projectID)
			if !ok {
				return nil, invalid("project %s does not exist", projectID)
			}
			// As for a project's client: no moving into an archived project.
			if p.Archived && projectID != cur.ProjectID {
				return nil, invalid("project %s is archived", p.Code)
			}
		}
		if in.Code != nil {
			code = *in.Code
		}
		if (in.ProjectID != nil || in.Code != nil) && !cur.Archived {
			if err := taskCodeFree(cat, id, projectID, code); err != nil {
				return nil, err
			}
		}
		if taskUnchanged(cur, in) {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), in, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Task{}, err
	}
	return s.GetTask(ctx, id)
}

func taskUnchanged(c model.Task, p events.TaskUpdatedV1) bool {
	return (p.ProjectID == nil || *p.ProjectID == c.ProjectID) && (p.Code == nil || *p.Code == c.Code) &&
		(p.Name == nil || *p.Name == c.Name) && (p.BillableDefault == nil || *p.BillableDefault == c.BillableDefault) &&
		(p.ExternalRefs == nil || sameRefs(*p.ExternalRefs, c.ExternalRefs))
}

// ArchiveTask archives a task.
func (s *Service) ArchiveTask(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findTask(cat, id)
		if !ok {
			return nil, notFound("task %s not found", id)
		}
		if cur.Archived {
			return nil, nil
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.TaskArchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// UnarchiveClient makes an archived client active again (CCR MCP-2).
// Unarchiving an active client is a no-op. It is a conflict when an active
// client now has the same code (codes are unique among active clients).
// Archive does not cascade, so neither does unarchive: the client's projects
// keep their own archived state.
func (s *Service) UnarchiveClient(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findClient(cat, id)
		if !ok {
			return nil, notFound("client %s not found", id)
		}
		if !cur.Archived {
			return nil, nil
		}
		for _, x := range cat.Clients {
			if x.ID != id && !x.Archived && sameCode(x.Code, cur.Code) {
				return nil, conflict("an active client with code %q already exists; rename or archive it first", x.Code)
			}
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.ClientUnarchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// UnarchiveProject makes an archived project active again (see
// [Service.UnarchiveClient]). Its tasks keep their own archived state, and
// it may belong to an archived client, as it may after the client's
// archive.
func (s *Service) UnarchiveProject(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findProject(cat, id)
		if !ok {
			return nil, notFound("project %s not found", id)
		}
		if !cur.Archived {
			return nil, nil
		}
		if err := projectCodeFree(cat, id, cur.ClientID, cur.Code); err != nil {
			return nil, err
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.ProjectUnarchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// UnarchiveTask makes an archived task active again (see
// [Service.UnarchiveClient]).
func (s *Service) UnarchiveTask(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, err := pcatalog.Load(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		cur, ok := findTask(cat, id)
		if !ok {
			return nil, notFound("task %s not found", id)
		}
		if !cur.Archived {
			return nil, nil
		}
		if err := taskCodeFree(cat, id, cur.ProjectID, cur.Code); err != nil {
			return nil, err
		}
		d, err := s.draft(ctx, events.CatalogStream(id), events.TaskUnarchivedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// Version returns the stream version of a client, project, task or rule
// (kind "client", "project", "task" or "rule"): the value PATCH accepts as
// expected_version or If-Match and the API returns as ETag.
func (s *Service) Version(ctx context.Context, kind, id string) (int64, error) {
	return versionOf(ctx, s.DB, kind, id)
}

func versionOf(ctx context.Context, q db.DBTX, kind, id string) (int64, error) {
	qs := db.New(q)
	var v int64
	var err error
	switch kind {
	case "client":
		var r db.Client
		r, err = qs.GetClient(ctx, id)
		v = r.Version
	case "project":
		var r db.Project
		r, err = qs.GetProject(ctx, id)
		v = r.Version
	case "task":
		var r db.Task
		r, err = qs.GetTask(ctx, id)
		v = r.Version
	default:
		var r db.Rule
		r, err = qs.GetRule(ctx, id)
		v = r.Version
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, notFound("%s %s not found", kind, id)
	}
	return v, err
}

// checkVersion answers a conflict when expected is set and is not the
// item's current version (a lost update).
func checkVersion(ctx context.Context, tx store.Tx, kind, id string, expected *int64) error {
	if expected == nil {
		return nil
	}
	cur, err := versionOf(ctx, tx.DB(), kind, id)
	if err != nil {
		return err
	}
	if cur != *expected {
		return conflict("%s %s changed since you loaded it (version %d, you sent %d); reload and try again", kind, id, cur, *expected)
	}
	return nil
}

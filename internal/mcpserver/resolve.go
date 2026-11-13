package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/model"
)

// catalog is the client/project/task catalog, archived items included (so
// outputs can name an archived project an old entry still points to),
// indexed by id. Tools get it through [Server.catalog], cached for 30 s.
type catalog struct {
	model.Catalog
	clients  map[string]model.Client
	projects map[string]model.Project
	tasks    map[string]model.Task
}

func newCatalog(c model.Catalog) *catalog {
	cat := &catalog{Catalog: c, clients: map[string]model.Client{}, projects: map[string]model.Project{}, tasks: map[string]model.Task{}}
	for _, x := range c.Clients {
		cat.clients[x.ID] = x
	}
	for _, x := range c.Projects {
		cat.projects[x.ID] = x
	}
	for _, x := range c.Tasks {
		cat.tasks[x.ID] = x
	}
	return cat
}

// catalog returns the catalog (cached for cacheTTL). Write tools that
// change it call s.catalogCache.reset() afterwards.
func (s *Server) catalog(ctx context.Context) (*catalog, error) {
	return s.catalogCache.get(ctx, s.clock, s.loadCatalog)
}

// catalogCovering is [Server.catalog], reloaded once when the cached
// catalog does not know one of ids (project, task or client ids an output
// is about to name), so an item created within the cache window is named
// rather than shown as a bare id. Empty ids are ignored.
func (s *Server) catalogCovering(ctx context.Context, ids ...string) (*catalog, error) {
	cat, err := s.catalog(ctx)
	if err != nil || cat.knows(ids...) {
		return cat, err
	}
	s.catalogCache.reset()
	return s.catalog(ctx)
}

// knows reports whether every non-empty id is a client, project or task.
func (c *catalog) knows(ids ...string) bool {
	for _, id := range ids {
		if id == "" {
			continue
		}
		_, p := c.projects[id]
		_, t := c.tasks[id]
		_, k := c.clients[id]
		if !p && !t && !k {
			return false
		}
	}
	return true
}

func (s *Server) loadCatalog(ctx context.Context) (*catalog, error) {
	var c model.Catalog
	if err := s.conn.get(ctx, "/api/clients?include_archived=true", &c.Clients); err != nil {
		return nil, err
	}
	if err := s.conn.get(ctx, "/api/projects?include_archived=true", &c.Projects); err != nil {
		return nil, err
	}
	if err := s.conn.get(ctx, "/api/tasks?include_archived=true", &c.Tasks); err != nil {
		return nil, err
	}
	return newCatalog(c), nil
}

// candidateLimit caps the candidates an unknown-value error lists.
const candidateLimit = 40

// resolveProject resolves a project input (docs/MCP-PLAN.md §5.1): an id
// or a code, compared case-insensitively, among active projects. An
// unknown value lists the active projects; an ambiguous one lists the
// matches (id, code, name, client). A miss is retried once on a freshly
// loaded catalog, so a project created moments ago is found.
func (s *Server) resolveProject(ctx context.Context, in string) (model.Project, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return model.Project{}, errorf("project is empty; give a project id or code (list_projects lists them)")
	}
	for fresh := false; ; fresh = true {
		cat, err := s.catalog(ctx)
		if err != nil {
			return model.Project{}, err
		}
		var active, hits []model.Project
		for _, p := range cat.Projects {
			if p.Archived {
				continue
			}
			active = append(active, p)
			if strings.EqualFold(p.ID, in) || strings.EqualFold(p.Code, in) {
				hits = append(hits, p)
			}
		}
		switch {
		case len(hits) == 1:
			return hits[0], nil
		case len(hits) > 1:
			return model.Project{}, errorf(fmt.Sprintf("project %q is ambiguous; use one of these ids:\n%s", in, cat.projectCandidates(hits)))
		case !fresh:
			s.catalogCache.reset()
			continue
		}
		return model.Project{}, errorf(fmt.Sprintf("no active project has the id or code %q; active projects:\n%s", in, cat.projectCandidates(active)))
	}
}

// resolveTask resolves a task input within project p, like
// [Server.resolveProject].
func (s *Server) resolveTask(ctx context.Context, p model.Project, in string) (model.Task, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return model.Task{}, errorf("task is empty; give a task id or code of project " + p.Code)
	}
	for fresh := false; ; fresh = true {
		cat, err := s.catalog(ctx)
		if err != nil {
			return model.Task{}, err
		}
		var active, hits []model.Task
		for _, t := range cat.Tasks {
			if t.Archived || t.ProjectID != p.ID {
				continue
			}
			active = append(active, t)
			if strings.EqualFold(t.ID, in) || strings.EqualFold(t.Code, in) {
				hits = append(hits, t)
			}
		}
		switch {
		case len(hits) == 1:
			return hits[0], nil
		case len(hits) > 1:
			return model.Task{}, errorf(fmt.Sprintf("task %q is ambiguous in project %s; use one of these ids:\n%s", in, p.Code, cat.taskCandidates(hits)))
		case !fresh:
			s.catalogCache.reset()
			continue
		}
		if len(active) == 0 {
			return model.Task{}, errorf(fmt.Sprintf("project %s has no active tasks; leave task out", p.Code))
		}
		return model.Task{}, errorf(fmt.Sprintf("project %s has no active task with the id or code %q; its tasks:\n%s", p.Code, in, cat.taskCandidates(active)))
	}
}

// projectCandidates lists projects one per line, by code.
func (c *catalog) projectCandidates(ps []model.Project) string {
	ps = slices.Clone(ps)
	slices.SortFunc(ps, func(a, b model.Project) int { return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.ID, b.ID)) })
	var b strings.Builder
	for i, p := range ps {
		if i == candidateLimit {
			fmt.Fprintf(&b, "… and %d more (list_projects lists them all)\n", len(ps)-i)
			break
		}
		client := "none"
		if cl, ok := c.clients[p.ClientID]; ok {
			client = cl.Code + " (" + cl.Name + ")"
		}
		fmt.Fprintf(&b, "- id %s, code %s, name %q, client %s\n", p.ID, p.Code, p.Name, client)
	}
	if len(ps) == 0 {
		b.WriteString("(none)\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// taskCandidates lists tasks one per line, by code.
func (c *catalog) taskCandidates(ts []model.Task) string {
	ts = slices.Clone(ts)
	slices.SortFunc(ts, func(a, b model.Task) int { return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.ID, b.ID)) })
	var b strings.Builder
	for i, t := range ts {
		if i == candidateLimit {
			fmt.Fprintf(&b, "… and %d more (list_projects lists them all)\n", len(ts)-i)
			break
		}
		fmt.Fprintf(&b, "- id %s, code %s, name %q\n", t.ID, t.Code, t.Name)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

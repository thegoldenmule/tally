// Package catalog is the catalog/rules/week/approval/export API slice
// (contract C4; handlers owned by WP I, PLAN.md §6.4, §8.1, §9, §18). The
// handlers validate the request and delegate to internal/commands/catalog;
// with no service (spec generation) every operation returns 501.
package catalog

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	catcmd "github.com/thegoldenmule/tally/internal/commands/catalog"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Deps are the handler dependencies.
type Deps struct {
	// Service runs the commands and queries. Nil leaves every operation a 501
	// stub (spec generation).
	Service *catcmd.Service
}

// Register registers the slice's operations on api.
func Register(api huma.API, d Deps) {
	h := &handlers{d: d}
	tag := []string{apitypes.TagCatalog}
	reg := func(op huma.Operation) huma.Operation { op.Tags = tag; return op }

	huma.Register(api, reg(huma.Operation{OperationID: "approveDay", Method: http.MethodPost, Path: "/api/days/{date}/approve",
		Summary: "Approve a day (locks its entries)", Errors: apitypes.ErrsCommand}), h.approveDay)
	huma.Register(api, reg(huma.Operation{OperationID: "reopenDay", Method: http.MethodPost, Path: "/api/days/{date}/reopen",
		Summary: "Reopen an approved day", Errors: apitypes.ErrsCommand}), h.reopenDay)
	huma.Register(api, reg(huma.Operation{OperationID: "getWeek", Method: http.MethodGet, Path: "/api/weeks/{isoWeek}",
		Summary: "Week totals: days × projects", Errors: apitypes.ErrsRead}), h.getWeek)

	huma.Register(api, reg(huma.Operation{OperationID: "listClients", Method: http.MethodGet, Path: "/api/clients", Summary: "List clients"}), h.listClients)
	huma.Register(api, reg(huma.Operation{OperationID: "createClient", Method: http.MethodPost, Path: "/api/clients", DefaultStatus: http.StatusCreated,
		Summary: "Create a client", Errors: apitypes.ErrsCreate}), h.createClient)
	huma.Register(api, reg(huma.Operation{OperationID: "getClient", Method: http.MethodGet, Path: "/api/clients/{id}", Summary: "Get a client", Errors: apitypes.ErrsRead}), h.getClient)
	huma.Register(api, reg(huma.Operation{OperationID: "patchClient", Method: http.MethodPatch, Path: "/api/clients/{id}",
		Summary: "Patch a client", Errors: apitypes.ErrsCommand}), h.patchClient)
	huma.Register(api, reg(huma.Operation{OperationID: "archiveClient", Method: http.MethodDelete, Path: "/api/clients/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Archive a client", Errors: apitypes.ErrsRead}), h.archiveClient)
	huma.Register(api, reg(huma.Operation{OperationID: "unarchiveClient", Method: http.MethodPost, Path: "/api/clients/{id}/unarchive", DefaultStatus: http.StatusNoContent,
		Summary: "Unarchive a client", Description: "Makes an archived client active again; an active one is left as it is. 409 when an active client now has the same code.",
		Errors: errsUnarchive}), h.unarchiveClient)

	huma.Register(api, reg(huma.Operation{OperationID: "listProjects", Method: http.MethodGet, Path: "/api/projects", Summary: "List projects"}), h.listProjects)
	huma.Register(api, reg(huma.Operation{OperationID: "createProject", Method: http.MethodPost, Path: "/api/projects", DefaultStatus: http.StatusCreated,
		Summary: "Create a project", Errors: apitypes.ErrsCreate}), h.createProject)
	huma.Register(api, reg(huma.Operation{OperationID: "getProject", Method: http.MethodGet, Path: "/api/projects/{id}", Summary: "Get a project", Errors: apitypes.ErrsRead}), h.getProject)
	huma.Register(api, reg(huma.Operation{OperationID: "patchProject", Method: http.MethodPatch, Path: "/api/projects/{id}",
		Summary: "Patch a project", Errors: apitypes.ErrsCommand}), h.patchProject)
	huma.Register(api, reg(huma.Operation{OperationID: "archiveProject", Method: http.MethodDelete, Path: "/api/projects/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Archive a project", Errors: apitypes.ErrsRead}), h.archiveProject)
	huma.Register(api, reg(huma.Operation{OperationID: "unarchiveProject", Method: http.MethodPost, Path: "/api/projects/{id}/unarchive", DefaultStatus: http.StatusNoContent,
		Summary: "Unarchive a project", Description: "Makes an archived project active again; an active one is left as it is. 409 when an active project now has the same code.",
		Errors: errsUnarchive}), h.unarchiveProject)

	huma.Register(api, reg(huma.Operation{OperationID: "listTasks", Method: http.MethodGet, Path: "/api/tasks", Summary: "List tasks"}), h.listTasks)
	huma.Register(api, reg(huma.Operation{OperationID: "createTask", Method: http.MethodPost, Path: "/api/tasks", DefaultStatus: http.StatusCreated,
		Summary: "Create a task", Errors: apitypes.ErrsCreate}), h.createTask)
	huma.Register(api, reg(huma.Operation{OperationID: "getTask", Method: http.MethodGet, Path: "/api/tasks/{id}", Summary: "Get a task", Errors: apitypes.ErrsRead}), h.getTask)
	huma.Register(api, reg(huma.Operation{OperationID: "patchTask", Method: http.MethodPatch, Path: "/api/tasks/{id}",
		Summary: "Patch a task", Errors: apitypes.ErrsCommand}), h.patchTask)
	huma.Register(api, reg(huma.Operation{OperationID: "archiveTask", Method: http.MethodDelete, Path: "/api/tasks/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Archive a task", Errors: apitypes.ErrsRead}), h.archiveTask)
	huma.Register(api, reg(huma.Operation{OperationID: "unarchiveTask", Method: http.MethodPost, Path: "/api/tasks/{id}/unarchive", DefaultStatus: http.StatusNoContent,
		Summary: "Unarchive a task", Description: "Makes an archived task active again; an active one is left as it is. 409 when an active task now has the same code.",
		Errors: errsUnarchive}), h.unarchiveTask)

	huma.Register(api, reg(huma.Operation{OperationID: "listRules", Method: http.MethodGet, Path: "/api/rules", Summary: "List rules by descending priority"}), h.listRules)
	huma.Register(api, reg(huma.Operation{OperationID: "createRule", Method: http.MethodPost, Path: "/api/rules", DefaultStatus: http.StatusCreated,
		Summary: "Create a rule", Errors: apitypes.ErrsCreate}), h.createRule)
	huma.Register(api, reg(huma.Operation{OperationID: "getRule", Method: http.MethodGet, Path: "/api/rules/{id}", Summary: "Get a rule", Errors: apitypes.ErrsRead}), h.getRule)
	huma.Register(api, reg(huma.Operation{OperationID: "updateRule", Method: http.MethodPatch, Path: "/api/rules/{id}",
		Summary: "Update a rule", Errors: apitypes.ErrsCommand}), h.updateRule)
	huma.Register(api, reg(huma.Operation{OperationID: "deleteRule", Method: http.MethodDelete, Path: "/api/rules/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a rule", Errors: apitypes.ErrsRead}), h.deleteRule)
	huma.Register(api, reg(huma.Operation{OperationID: "testRule", Method: http.MethodPost, Path: "/api/rules/{id}/test",
		Summary: "Show what a rule matches on a past day", Errors: apitypes.ErrsRead}), h.testRule)

	huma.Register(api, reg(huma.Operation{OperationID: "exportEntries", Method: http.MethodPost, Path: "/api/export",
		Summary: "Export approved entries to a file in exports/", Errors: []int{400, 422}}), h.exportEntries)
}

type handlers struct{ d Deps }

// errsUnarchive are the errors of an unarchive: a read by id, plus 409 for a
// code an active item took while this one was archived.
var errsUnarchive = []int{400, 404, 409}

// DateInput selects a local day.
type DateInput struct {
	Date model.LocalDate `path:"date" format:"date" doc:"Local day, YYYY-MM-DD"`
}

// ApproveDayBody approves the day as the client saw it.
type ApproveDayBody struct {
	// EntriesHash is the DayModel entries_hash the user reviewed; a different
	// current hash returns 409.
	EntriesHash string `json:"entries_hash"`
}

// ApproveDayInput is the approveDay request.
type ApproveDayInput struct {
	DateInput
	Body ApproveDayBody
}

// DayStatusBody is the approval state of a day.
type DayStatusBody struct {
	Date          model.LocalDate `json:"date"`
	Status        model.DayStatus `json:"status" enum:"open,approved"`
	ApprovedAt    *time.Time      `json:"approved_at,omitempty"`
	EntriesHash   string          `json:"entries_hash"`
	CorrelationID string          `json:"correlation_id"`
}

// DayStatusOutput is the approveDay/reopenDay response.
type DayStatusOutput struct {
	Body DayStatusBody
}

// WeekInput selects an ISO week.
type WeekInput struct {
	Week model.ISOWeek `path:"isoWeek" pattern:"^[0-9]{4}-W[0-9]{2}$" doc:"ISO week, e.g. 2026-W45"`
}

// WeekOutput is the getWeek response.
type WeekOutput struct {
	Body model.WeekModel
}

// IDInput selects a catalog item or rule.
type IDInput struct {
	ID string `path:"id"`
}

// ListInput filters catalog lists.
type ListInput struct {
	IncludeArchived bool `query:"include_archived" doc:"Include archived items"`
}

// ClientBody creates a client.
type ClientBody struct {
	Code            string            `json:"code" minLength:"1"`
	Name            string            `json:"name" minLength:"1"`
	BillableDefault bool              `json:"billable_default" required:"false"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ClientPatch patches a client; absent fields are unchanged.
type ClientPatch struct {
	ExpectedVersion *int64             `json:"expected_version,omitempty" doc:"Reject with 409 unless the item is at this version (also accepted as If-Match)"`
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"When present, replaces the whole map; {} clears it"`
}

// ProjectBody creates a project.
type ProjectBody struct {
	ClientID        string            `json:"client_id,omitempty"`
	Code            string            `json:"code" minLength:"1"`
	Name            string            `json:"name" minLength:"1"`
	BillableDefault bool              `json:"billable_default" required:"false"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ProjectPatch patches a project.
type ProjectPatch struct {
	ExpectedVersion *int64             `json:"expected_version,omitempty" doc:"Reject with 409 unless the item is at this version (also accepted as If-Match)"`
	ClientID        *string            `json:"client_id,omitempty"`
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"When present, replaces the whole map; {} clears it"`
}

// TaskBody creates a task.
type TaskBody struct {
	ProjectID       string            `json:"project_id" minLength:"1"`
	Code            string            `json:"code" minLength:"1"`
	Name            string            `json:"name" minLength:"1"`
	BillableDefault bool              `json:"billable_default" required:"false"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// TaskPatch patches a task.
type TaskPatch struct {
	ExpectedVersion *int64             `json:"expected_version,omitempty" doc:"Reject with 409 unless the item is at this version (also accepted as If-Match)"`
	ProjectID       *string            `json:"project_id,omitempty"`
	Code            *string            `json:"code,omitempty"`
	Name            *string            `json:"name,omitempty"`
	BillableDefault *bool              `json:"billable_default,omitempty"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" doc:"When present, replaces the whole map; {} clears it"`
}

// RuleBody is a rule without its id (create and full update).
type RuleBody struct {
	Priority int             `json:"priority"`
	Enabled  bool            `json:"enabled"`
	Match    model.RuleMatch `json:"match"`
	Then     model.RuleThen  `json:"then"`
}

// RuleUpdateBody replaces a rule; ExpectedVersion makes it conditional.
type RuleUpdateBody struct {
	RuleBody
	ExpectedVersion *int64 `json:"expected_version,omitempty" doc:"Reject with 409 unless the item is at this version (also accepted as If-Match)"`
}

// IDPatch is a conditional PATCH: a path id, an optional If-Match (the item's
// version, as returned in ETag) and a body.
type IDPatch[T any] struct {
	ID      string `path:"id"`
	IfMatch string `header:"If-Match" required:"false" doc:"Item version; alternative to expected_version"`
	Body    T
}

// Versioned is a response whose ETag header is the item's version.
type Versioned[T any] struct {
	ETag string `header:"ETag"`
	Body T
}

// Body wraps a request body.
type Body[T any] struct {
	Body T
}

// IDBody is a request with a path id and a body.
type IDBody[T any] struct {
	ID   string `path:"id"`
	Body T
}

// RuleTestInput tests a rule against a past day.
type RuleTestInput struct {
	ID   string          `path:"id"`
	Date model.LocalDate `query:"date" format:"date" required:"true" doc:"Local day to test against"`
}

// RuleTestMatch is one piece of evidence a rule matched.
type RuleTestMatch struct {
	Kind      model.EvidenceKind `json:"kind" enum:"turn,meeting,commit"`
	Ref       string             `json:"ref"`
	Start     time.Time          `json:"start"`
	End       time.Time          `json:"end"`
	Label     string             `json:"label"`
	Seconds   int64              `json:"seconds"`
	RuleID    string             `json:"rule_id,omitempty" doc:"Winning rule for this segment with the tested rule enabled"`
	ProjectID string             `json:"project_id,omitempty" doc:"Project assigned by the winning rule"`
}

// RuleTestResult lists what the rule would map on the day.
type RuleTestResult struct {
	Date    model.LocalDate `json:"date"`
	Matches []RuleTestMatch `json:"matches"`
	Seconds int64           `json:"seconds"`
	// ShadowedBy lists other rules that win for some of the matches.
	ShadowedBy []string `json:"shadowed_by"`
	// Ties lists rules with this rule's priority that also match some of the
	// same evidence: a configuration error that leaves the evidence unmapped.
	Ties []string `json:"ties"`
}

// ExportBody selects approved days to export (to is inclusive).
type ExportBody struct {
	From   model.LocalDate `json:"from"`
	To     model.LocalDate `json:"to"`
	Format string          `json:"format" enum:"csv,json"`
}

// ExportResult describes the written file.
type ExportResult struct {
	Exporter string            `json:"exporter"`
	Artifact string            `json:"artifact" doc:"File path under exports/"`
	EntryIDs []string          `json:"entry_ids"`
	Days     []model.LocalDate `json:"days" doc:"Approved days included"`
	Skipped  []model.LocalDate `json:"skipped" doc:"Days in range that are not approved but have entries"`
	// AlreadyExported lists approved days left out because an earlier export
	// by the same exporter covers them.
	AlreadyExported []model.LocalDate `json:"already_exported" doc:"Approved days an earlier export had already covered (unchanged since approval)"`
	// Reused is true when every approved day was already exported: the
	// artifact is the earlier file and nothing was written.
	Reused bool `json:"reused"`
	// Content is the artifact's text, so the UI can copy it to the clipboard.
	Content string `json:"content" doc:"The artifact's text"`
}

// Out wraps a response body.
type Out[T any] struct {
	Body T
}

// mapErr maps a command error to its HTTP problem.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var herr huma.StatusError
	if errors.As(err, &herr) {
		return err
	}
	if daymodel.IsZoneUnknown(err) {
		return huma.Error409Conflict("the time zone setting is \"system\" but this system's zone has no IANA name: set the timezone setting")
	}
	switch catcmd.KindOf(err) {
	case catcmd.KindNotFound:
		return huma.Error404NotFound(err.Error())
	case catcmd.KindConflict:
		return huma.Error409Conflict(conflictMessage(err))
	case catcmd.KindInvalid:
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return err
}

func conflictMessage(err error) string {
	var e *catcmd.Error
	if errors.As(err, &e) {
		return e.Msg
	}
	return "the data changed since you read it; reload and try again"
}

// svc returns the service or a 501 for the operation.
func (h *handlers) svc(op string) (*catcmd.Service, error) {
	if h.d.Service == nil {
		return nil, apitypes.NotImplemented(op)
	}
	return h.d.Service, nil
}

func statusOutput(s catcmd.DayStatus) *DayStatusOutput {
	return &DayStatusOutput{Body: DayStatusBody{Date: s.Date, Status: s.Status, ApprovedAt: s.ApprovedAt,
		EntriesHash: s.EntriesHash, CorrelationID: s.CorrelationID}}
}

func (h *handlers) approveDay(ctx context.Context, in *ApproveDayInput) (*DayStatusOutput, error) {
	s, err := h.svc("approveDay")
	if err != nil {
		return nil, err
	}
	st, err := s.ApproveDay(ctx, in.Date, in.Body.EntriesHash)
	if err != nil {
		return nil, mapErr(err)
	}
	return statusOutput(st), nil
}

func (h *handlers) reopenDay(ctx context.Context, in *DateInput) (*DayStatusOutput, error) {
	s, err := h.svc("reopenDay")
	if err != nil {
		return nil, err
	}
	st, err := s.ReopenDay(ctx, in.Date)
	if err != nil {
		return nil, mapErr(err)
	}
	return statusOutput(st), nil
}

func (h *handlers) getWeek(ctx context.Context, in *WeekInput) (*WeekOutput, error) {
	s, err := h.svc("getWeek")
	if err != nil {
		return nil, err
	}
	w, err := s.Week(ctx, in.Week)
	if err != nil {
		return nil, mapErr(err)
	}
	return &WeekOutput{Body: w}, nil
}

func (h *handlers) listClients(ctx context.Context, in *ListInput) (*Out[[]model.Client], error) {
	s, err := h.svc("listClients")
	if err != nil {
		return nil, err
	}
	c, err := s.Catalog(ctx, in.IncludeArchived)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[[]model.Client]{Body: c.Clients}, nil
}

func (h *handlers) createClient(ctx context.Context, in *Body[ClientBody]) (*Out[model.Client], error) {
	s, err := h.svc("createClient")
	if err != nil {
		return nil, err
	}
	b := in.Body
	c, err := s.CreateClient(ctx, events.ClientCreatedV1{Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs})
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[model.Client]{Body: c}, nil
}

func (h *handlers) getClient(ctx context.Context, in *IDInput) (*Versioned[model.Client], error) {
	s, err := h.svc("getClient")
	if err != nil {
		return nil, err
	}
	v, err := s.GetClient(ctx, in.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "client", in.ID, v)
}

func (h *handlers) patchClient(ctx context.Context, in *IDPatch[ClientPatch]) (*Versioned[model.Client], error) {
	s, err := h.svc("patchClient")
	if err != nil {
		return nil, err
	}
	b := in.Body
	exp, err := expectedVersion(in.IfMatch, b.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	v, err := s.PatchClient(ctx, in.ID, events.ClientUpdatedV1{Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs}, exp)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "client", in.ID, v)
}

func (h *handlers) archiveClient(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("archiveClient")
	if err != nil {
		return nil, err
	}
	if err := s.ArchiveClient(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) unarchiveClient(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("unarchiveClient")
	if err != nil {
		return nil, err
	}
	if err := s.UnarchiveClient(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) listProjects(ctx context.Context, in *ListInput) (*Out[[]model.Project], error) {
	s, err := h.svc("listProjects")
	if err != nil {
		return nil, err
	}
	c, err := s.Catalog(ctx, in.IncludeArchived)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[[]model.Project]{Body: c.Projects}, nil
}

func (h *handlers) createProject(ctx context.Context, in *Body[ProjectBody]) (*Out[model.Project], error) {
	s, err := h.svc("createProject")
	if err != nil {
		return nil, err
	}
	b := in.Body
	p, err := s.CreateProject(ctx, events.ProjectCreatedV1{ClientID: b.ClientID, Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs})
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[model.Project]{Body: p}, nil
}

func (h *handlers) getProject(ctx context.Context, in *IDInput) (*Versioned[model.Project], error) {
	s, err := h.svc("getProject")
	if err != nil {
		return nil, err
	}
	v, err := s.GetProject(ctx, in.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "project", in.ID, v)
}

func (h *handlers) patchProject(ctx context.Context, in *IDPatch[ProjectPatch]) (*Versioned[model.Project], error) {
	s, err := h.svc("patchProject")
	if err != nil {
		return nil, err
	}
	b := in.Body
	exp, err := expectedVersion(in.IfMatch, b.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	v, err := s.PatchProject(ctx, in.ID, events.ProjectUpdatedV1{ClientID: b.ClientID, Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs}, exp)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "project", in.ID, v)
}

func (h *handlers) archiveProject(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("archiveProject")
	if err != nil {
		return nil, err
	}
	if err := s.ArchiveProject(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) unarchiveProject(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("unarchiveProject")
	if err != nil {
		return nil, err
	}
	if err := s.UnarchiveProject(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) listTasks(ctx context.Context, in *ListInput) (*Out[[]model.Task], error) {
	s, err := h.svc("listTasks")
	if err != nil {
		return nil, err
	}
	c, err := s.Catalog(ctx, in.IncludeArchived)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[[]model.Task]{Body: c.Tasks}, nil
}

func (h *handlers) createTask(ctx context.Context, in *Body[TaskBody]) (*Out[model.Task], error) {
	s, err := h.svc("createTask")
	if err != nil {
		return nil, err
	}
	b := in.Body
	t, err := s.CreateTask(ctx, events.TaskCreatedV1{ProjectID: b.ProjectID, Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs})
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[model.Task]{Body: t}, nil
}

func (h *handlers) getTask(ctx context.Context, in *IDInput) (*Versioned[model.Task], error) {
	s, err := h.svc("getTask")
	if err != nil {
		return nil, err
	}
	v, err := s.GetTask(ctx, in.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "task", in.ID, v)
}

func (h *handlers) patchTask(ctx context.Context, in *IDPatch[TaskPatch]) (*Versioned[model.Task], error) {
	s, err := h.svc("patchTask")
	if err != nil {
		return nil, err
	}
	b := in.Body
	exp, err := expectedVersion(in.IfMatch, b.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	v, err := s.PatchTask(ctx, in.ID, events.TaskUpdatedV1{ProjectID: b.ProjectID, Code: b.Code, Name: b.Name, BillableDefault: b.BillableDefault, ExternalRefs: b.ExternalRefs}, exp)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "task", in.ID, v)
}

func (h *handlers) archiveTask(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("archiveTask")
	if err != nil {
		return nil, err
	}
	if err := s.ArchiveTask(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) unarchiveTask(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("unarchiveTask")
	if err != nil {
		return nil, err
	}
	if err := s.UnarchiveTask(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) listRules(ctx context.Context, _ *struct{}) (*Out[[]model.Rule], error) {
	s, err := h.svc("listRules")
	if err != nil {
		return nil, err
	}
	r, err := s.ListRules(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[[]model.Rule]{Body: r}, nil
}

func ruleOf(b RuleBody) model.Rule {
	return model.Rule{Priority: b.Priority, Enabled: b.Enabled, Match: b.Match, Then: b.Then}
}

func (h *handlers) createRule(ctx context.Context, in *Body[RuleBody]) (*Out[model.Rule], error) {
	s, err := h.svc("createRule")
	if err != nil {
		return nil, err
	}
	r, err := s.CreateRule(ctx, ruleOf(in.Body))
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[model.Rule]{Body: r}, nil
}

func (h *handlers) getRule(ctx context.Context, in *IDInput) (*Versioned[model.Rule], error) {
	s, err := h.svc("getRule")
	if err != nil {
		return nil, err
	}
	v, err := s.GetRule(ctx, in.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "rule", in.ID, v)
}

func (h *handlers) updateRule(ctx context.Context, in *IDPatch[RuleUpdateBody]) (*Versioned[model.Rule], error) {
	s, err := h.svc("updateRule")
	if err != nil {
		return nil, err
	}
	exp, err := expectedVersion(in.IfMatch, in.Body.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	r, err := s.UpdateRule(ctx, in.ID, ruleOf(in.Body.RuleBody), exp)
	if err != nil {
		return nil, mapErr(err)
	}
	return etagged(ctx, s, "rule", in.ID, r)
}

func (h *handlers) deleteRule(ctx context.Context, in *IDInput) (*struct{}, error) {
	s, err := h.svc("deleteRule")
	if err != nil {
		return nil, err
	}
	if err := s.DeleteRule(ctx, in.ID); err != nil {
		return nil, mapErr(err)
	}
	return &struct{}{}, nil
}

func (h *handlers) testRule(ctx context.Context, in *RuleTestInput) (*Out[RuleTestResult], error) {
	s, err := h.svc("testRule")
	if err != nil {
		return nil, err
	}
	t, err := s.TestRule(ctx, in.ID, in.Date)
	if err != nil {
		return nil, mapErr(err)
	}
	res := RuleTestResult{Date: t.Date, Matches: make([]RuleTestMatch, len(t.Matches)), Seconds: t.Seconds, ShadowedBy: t.ShadowedBy, Ties: t.Ties}
	for i, m := range t.Matches {
		res.Matches[i] = RuleTestMatch{Kind: m.Kind, Ref: m.Ref, Start: m.Start, End: m.End,
			Label: m.Label, Seconds: m.Seconds, RuleID: m.RuleID, ProjectID: m.ProjectID}
	}
	return &Out[RuleTestResult]{Body: res}, nil
}

func (h *handlers) exportEntries(ctx context.Context, in *Body[ExportBody]) (*Out[ExportResult], error) {
	s, err := h.svc("exportEntries")
	if err != nil {
		return nil, err
	}
	o, err := s.Export(ctx, in.Body.From, in.Body.To, in.Body.Format)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Out[ExportResult]{Body: ExportResult{Exporter: o.Exporter, Artifact: o.Artifact, EntryIDs: o.EntryIDs, Days: o.Days,
		Skipped: o.Skipped, AlreadyExported: o.AlreadyExported, Reused: o.Reused, Content: o.Content}}, nil
}

// expectedVersion picks the version a conditional PATCH carries: the body
// field, else If-Match (a decimal, optionally quoted).
func expectedVersion(ifMatch string, body *int64) (*int64, error) {
	if body != nil {
		return body, nil
	}
	v := strings.Trim(strings.TrimSpace(ifMatch), `"`)
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil, huma.Error400BadRequest("If-Match must be the item version as a decimal number")
	}
	return &n, nil
}

// etagged wraps v with the item's current version as ETag.
func etagged[T any](ctx context.Context, s *catcmd.Service, kind, id string, v T) (*Versioned[T], error) {
	ver, err := s.Version(ctx, kind, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Versioned[T]{ETag: strconv.FormatInt(ver, 10), Body: v}, nil
}

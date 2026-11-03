// Package catalog is the catalog/rules/week/approval/export API slice
// (contract C4; handlers owned by WP I, PLAN.md §6.4, §8.1, §9, §18). Until
// the handlers land every operation returns 501.
package catalog

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"tally/internal/api/apitypes"
	"tally/internal/model"
)

// Deps are the handler dependencies; WP I adds fields here.
type Deps struct{}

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

	huma.Register(api, reg(huma.Operation{OperationID: "listProjects", Method: http.MethodGet, Path: "/api/projects", Summary: "List projects"}), h.listProjects)
	huma.Register(api, reg(huma.Operation{OperationID: "createProject", Method: http.MethodPost, Path: "/api/projects", DefaultStatus: http.StatusCreated,
		Summary: "Create a project", Errors: apitypes.ErrsCreate}), h.createProject)
	huma.Register(api, reg(huma.Operation{OperationID: "getProject", Method: http.MethodGet, Path: "/api/projects/{id}", Summary: "Get a project", Errors: apitypes.ErrsRead}), h.getProject)
	huma.Register(api, reg(huma.Operation{OperationID: "patchProject", Method: http.MethodPatch, Path: "/api/projects/{id}",
		Summary: "Patch a project", Errors: apitypes.ErrsCommand}), h.patchProject)
	huma.Register(api, reg(huma.Operation{OperationID: "archiveProject", Method: http.MethodDelete, Path: "/api/projects/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Archive a project", Errors: apitypes.ErrsRead}), h.archiveProject)

	huma.Register(api, reg(huma.Operation{OperationID: "listTasks", Method: http.MethodGet, Path: "/api/tasks", Summary: "List tasks"}), h.listTasks)
	huma.Register(api, reg(huma.Operation{OperationID: "createTask", Method: http.MethodPost, Path: "/api/tasks", DefaultStatus: http.StatusCreated,
		Summary: "Create a task", Errors: apitypes.ErrsCreate}), h.createTask)
	huma.Register(api, reg(huma.Operation{OperationID: "getTask", Method: http.MethodGet, Path: "/api/tasks/{id}", Summary: "Get a task", Errors: apitypes.ErrsRead}), h.getTask)
	huma.Register(api, reg(huma.Operation{OperationID: "patchTask", Method: http.MethodPatch, Path: "/api/tasks/{id}",
		Summary: "Patch a task", Errors: apitypes.ErrsCommand}), h.patchTask)
	huma.Register(api, reg(huma.Operation{OperationID: "archiveTask", Method: http.MethodDelete, Path: "/api/tasks/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Archive a task", Errors: apitypes.ErrsRead}), h.archiveTask)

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
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ClientPatch patches a client; absent fields are unchanged.
type ClientPatch struct {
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
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// ProjectPatch patches a project.
type ProjectPatch struct {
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
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty"`
}

// TaskPatch patches a task.
type TaskPatch struct {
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
	Kind    model.EvidenceKind `json:"kind" enum:"turn,meeting,commit"`
	Ref     string             `json:"ref"`
	Start   time.Time          `json:"start"`
	End     time.Time          `json:"end"`
	Label   string             `json:"label"`
	Seconds int64              `json:"seconds"`
}

// RuleTestResult lists what the rule would map on the day.
type RuleTestResult struct {
	Date    model.LocalDate `json:"date"`
	Matches []RuleTestMatch `json:"matches"`
	Seconds int64           `json:"seconds"`
	// ShadowedBy lists higher-priority rules that win for some of the matches.
	ShadowedBy []string `json:"shadowed_by"`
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
	Skipped  []model.LocalDate `json:"skipped" doc:"Days in range that are not approved"`
}

// Out wraps a response body.
type Out[T any] struct {
	Body T
}

func (h *handlers) approveDay(context.Context, *ApproveDayInput) (*DayStatusOutput, error) {
	return nil, apitypes.NotImplemented("approveDay")
}

func (h *handlers) reopenDay(context.Context, *DateInput) (*DayStatusOutput, error) {
	return nil, apitypes.NotImplemented("reopenDay")
}

func (h *handlers) getWeek(context.Context, *WeekInput) (*WeekOutput, error) {
	return nil, apitypes.NotImplemented("getWeek")
}

func (h *handlers) listClients(context.Context, *ListInput) (*Out[[]model.Client], error) {
	return nil, apitypes.NotImplemented("listClients")
}

func (h *handlers) createClient(context.Context, *Body[ClientBody]) (*Out[model.Client], error) {
	return nil, apitypes.NotImplemented("createClient")
}

func (h *handlers) getClient(context.Context, *IDInput) (*Out[model.Client], error) {
	return nil, apitypes.NotImplemented("getClient")
}

func (h *handlers) patchClient(context.Context, *IDBody[ClientPatch]) (*Out[model.Client], error) {
	return nil, apitypes.NotImplemented("patchClient")
}

func (h *handlers) archiveClient(context.Context, *IDInput) (*struct{}, error) {
	return nil, apitypes.NotImplemented("archiveClient")
}

func (h *handlers) listProjects(context.Context, *ListInput) (*Out[[]model.Project], error) {
	return nil, apitypes.NotImplemented("listProjects")
}

func (h *handlers) createProject(context.Context, *Body[ProjectBody]) (*Out[model.Project], error) {
	return nil, apitypes.NotImplemented("createProject")
}

func (h *handlers) getProject(context.Context, *IDInput) (*Out[model.Project], error) {
	return nil, apitypes.NotImplemented("getProject")
}

func (h *handlers) patchProject(context.Context, *IDBody[ProjectPatch]) (*Out[model.Project], error) {
	return nil, apitypes.NotImplemented("patchProject")
}

func (h *handlers) archiveProject(context.Context, *IDInput) (*struct{}, error) {
	return nil, apitypes.NotImplemented("archiveProject")
}

func (h *handlers) listTasks(context.Context, *ListInput) (*Out[[]model.Task], error) {
	return nil, apitypes.NotImplemented("listTasks")
}

func (h *handlers) createTask(context.Context, *Body[TaskBody]) (*Out[model.Task], error) {
	return nil, apitypes.NotImplemented("createTask")
}

func (h *handlers) getTask(context.Context, *IDInput) (*Out[model.Task], error) {
	return nil, apitypes.NotImplemented("getTask")
}

func (h *handlers) patchTask(context.Context, *IDBody[TaskPatch]) (*Out[model.Task], error) {
	return nil, apitypes.NotImplemented("patchTask")
}

func (h *handlers) archiveTask(context.Context, *IDInput) (*struct{}, error) {
	return nil, apitypes.NotImplemented("archiveTask")
}

func (h *handlers) listRules(context.Context, *struct{}) (*Out[[]model.Rule], error) {
	return nil, apitypes.NotImplemented("listRules")
}

func (h *handlers) createRule(context.Context, *Body[RuleBody]) (*Out[model.Rule], error) {
	return nil, apitypes.NotImplemented("createRule")
}

func (h *handlers) getRule(context.Context, *IDInput) (*Out[model.Rule], error) {
	return nil, apitypes.NotImplemented("getRule")
}

func (h *handlers) updateRule(context.Context, *IDBody[RuleBody]) (*Out[model.Rule], error) {
	return nil, apitypes.NotImplemented("updateRule")
}

func (h *handlers) deleteRule(context.Context, *IDInput) (*struct{}, error) {
	return nil, apitypes.NotImplemented("deleteRule")
}

func (h *handlers) testRule(context.Context, *RuleTestInput) (*Out[RuleTestResult], error) {
	return nil, apitypes.NotImplemented("testRule")
}

func (h *handlers) exportEntries(context.Context, *Body[ExportBody]) (*Out[ExportResult], error) {
	return nil, apitypes.NotImplemented("exportEntries")
}

// Package sources is the calendars/repos API slice (contract C4; handlers
// owned by WP K, PLAN.md §7.3, §8.1, §9). Until the handlers land every
// operation returns 501.
//
// Calendar secrets (ICS URLs, CalDAV passwords) travel only in request
// bodies, go straight to the keyring, and are never returned or logged.
package sources

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tally/internal/api/apitypes"
	"tally/internal/model"
)

// Deps are the handler dependencies; WP K adds fields here.
type Deps struct{}

// Register registers the slice's operations on api.
func Register(api huma.API, d Deps) {
	h := &handlers{d: d}
	tag := []string{apitypes.TagSources}
	huma.Register(api, huma.Operation{OperationID: "listCalendars", Method: http.MethodGet, Path: "/api/calendars", Tags: tag,
		Summary: "List calendar sources"}, h.listCalendars)
	huma.Register(api, huma.Operation{OperationID: "addCalendar", Method: http.MethodPost, Path: "/api/calendars", Tags: tag, DefaultStatus: http.StatusCreated,
		Summary: "Add a calendar source (secret goes to the keyring)", Errors: []int{400, 422}}, h.addCalendar)
	huma.Register(api, huma.Operation{OperationID: "testCalendar", Method: http.MethodPost, Path: "/api/calendars/test", Tags: tag,
		Summary: "Test a calendar source without saving it", Errors: []int{400, 422}}, h.testCalendar)
	huma.Register(api, huma.Operation{OperationID: "syncCalendar", Method: http.MethodPost, Path: "/api/calendars/{id}/sync", Tags: tag, DefaultStatus: http.StatusAccepted,
		Summary: "Sync a calendar source now", Errors: apitypes.ErrsRead}, h.syncCalendar)
	huma.Register(api, huma.Operation{OperationID: "patchCalendar", Method: http.MethodPatch, Path: "/api/calendars/{id}", Tags: tag,
		Summary: "Rename a source or change its approved hosts", Errors: []int{400, 404, 422}}, h.patchCalendar)
	huma.Register(api, huma.Operation{OperationID: "removeCalendar", Method: http.MethodDelete, Path: "/api/calendars/{id}", Tags: tag, DefaultStatus: http.StatusNoContent,
		Summary: "Remove a calendar source", Errors: apitypes.ErrsRead}, h.removeCalendar)
	huma.Register(api, huma.Operation{OperationID: "listRepos", Method: http.MethodGet, Path: "/api/repos", Tags: tag,
		Summary: "List discovered repositories"}, h.listRepos)
	huma.Register(api, huma.Operation{OperationID: "patchRepo", Method: http.MethodPatch, Path: "/api/repos/{id}", Tags: tag,
		Summary: "Ignore or un-ignore a repository (repo.updated)", Errors: apitypes.ErrsRead}, h.patchRepo)
}

type handlers struct{ d Deps }

// CalendarSourceBody configures a calendar. Which fields apply depends on
// Kind: ics_url uses URL; ics_file uses Path; caldav uses URL, Username and
// Password (an app-specific password for iCloud).
type CalendarSourceBody struct {
	Kind        model.CalendarSourceKind `json:"kind" enum:"ics_url,ics_file,caldav"`
	DisplayName string                   `json:"display_name" minLength:"1"`
	URL         string                   `json:"url,omitempty" doc:"Secret: stored in the keyring, never returned"`
	Path        string                   `json:"path,omitempty" doc:"Local .ics file"`
	Username    string                   `json:"username,omitempty"`
	Password    string                   `json:"password,omitempty" doc:"Secret: stored in the keyring, never returned"`
	// ApprovedHosts pre-approves redirect or discovery hosts reported by testCalendar.
	ApprovedHosts []string `json:"approved_hosts,omitempty"`
}

// CalendarSourceInput is the addCalendar/testCalendar request.
type CalendarSourceInput struct {
	Body CalendarSourceBody
}

// CalendarTestResult reports a dry-run fetch.
type CalendarTestResult struct {
	OK          bool `json:"ok"`
	Occurrences int  `json:"occurrences" doc:"Occurrences inside the -21d/+2d window"`
	// HostsNeedingApproval are redirect or discovery hosts that the user must
	// approve before the source can be saved or synced (PLAN.md §10.6).
	HostsNeedingApproval []string `json:"hosts_needing_approval"`
	Error                string   `json:"error,omitempty"`
}

// CalendarPatchBody patches a source; absent fields are unchanged.
type CalendarPatchBody struct {
	DisplayName   *string   `json:"display_name,omitempty"`
	ApprovedHosts *[]string `json:"approved_hosts,omitempty" doc:"When present, replaces the list; [] clears it"`
}

// IDInput selects a source or repo.
type IDInput struct {
	ID string `path:"id"`
}

// CalendarPatchInput is the patchCalendar request.
type CalendarPatchInput struct {
	ID   string `path:"id"`
	Body CalendarPatchBody
}

// RepoPatchBody patches a repo.
type RepoPatchBody struct {
	Ignored *bool `json:"ignored,omitempty"`
}

// RepoPatchInput is the patchRepo request.
type RepoPatchInput struct {
	ID   string `path:"id"`
	Body RepoPatchBody
}

// CalendarsOutput lists sources.
type CalendarsOutput struct {
	Body []model.CalendarSource
}

// CalendarOutput is one source.
type CalendarOutput struct {
	Body model.CalendarSource
}

// CalendarTestOutput is the testCalendar response.
type CalendarTestOutput struct {
	Body CalendarTestResult
}

// ReposOutput lists repos.
type ReposOutput struct {
	Body []model.Repo
}

// RepoOutput is one repo.
type RepoOutput struct {
	Body model.Repo
}

func (h *handlers) listCalendars(context.Context, *struct{}) (*CalendarsOutput, error) {
	return nil, apitypes.NotImplemented("listCalendars")
}

func (h *handlers) addCalendar(context.Context, *CalendarSourceInput) (*CalendarOutput, error) {
	return nil, apitypes.NotImplemented("addCalendar")
}

func (h *handlers) testCalendar(context.Context, *CalendarSourceInput) (*CalendarTestOutput, error) {
	return nil, apitypes.NotImplemented("testCalendar")
}

func (h *handlers) syncCalendar(context.Context, *IDInput) (*CalendarOutput, error) {
	return nil, apitypes.NotImplemented("syncCalendar")
}

func (h *handlers) patchCalendar(context.Context, *CalendarPatchInput) (*CalendarOutput, error) {
	return nil, apitypes.NotImplemented("patchCalendar")
}

func (h *handlers) removeCalendar(context.Context, *IDInput) (*struct{}, error) {
	return nil, apitypes.NotImplemented("removeCalendar")
}

func (h *handlers) listRepos(context.Context, *struct{}) (*ReposOutput, error) {
	return nil, apitypes.NotImplemented("listRepos")
}

func (h *handlers) patchRepo(context.Context, *RepoPatchInput) (*RepoOutput, error) {
	return nil, apitypes.NotImplemented("patchRepo")
}

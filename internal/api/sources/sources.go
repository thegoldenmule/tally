// Package sources is the calendars/repos API slice (contract C4; handlers
// owned by WP K, PLAN.md §7.3, §8.1, §9). An operation whose dependencies
// are not wired returns 501.
//
// Calendar secrets (ICS URLs, CalDAV passwords) travel only in request
// bodies, go straight to the keyring, and are never returned or logged.
//
// Redirect hosts (PLAN.md §10.6): a source may only talk to its own host
// and the hosts the user approved. testCalendar fetches through the egress
// client with exactly those rules; when a redirect leads elsewhere, the
// refused host is reported in hosts_needing_approval, and the UI saves the
// hosts the user approves in approved_hosts (addCalendar, patchCalendar).
package sources

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Deps are the handler dependencies. Calendar operations need Calendars;
// repo operations need Read and Appender. An unset dependency makes its
// operations return 501.
type Deps struct {
	// Calendars configures, tests and syncs calendar sources
	// (sources/calsvc adapts the calendar package; the API cannot import
	// it directly).
	Calendars Calendars
	// Read is a read handle on the projections (the read pool).
	Read db.DBTX
	// Appender appends repo.updated (the ignore toggle).
	Appender store.Appender
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Calendars is the calendar side of Settings → Sources.
type Calendars interface {
	// List returns the configured sources with their sync status.
	List(ctx context.Context) ([]model.CalendarSource, error)
	// Add stores the secret, appends calendar.source_added, asks the poller
	// to sync and returns the new id.
	Add(ctx context.Context, b CalendarSourceBody) (string, error)
	// Test fetches a source without saving it.
	Test(ctx context.Context, b CalendarSourceBody) (CalendarTestResult, error)
	// Update renames a source, replaces its approved hosts and sets its
	// private-address opt-in.
	Update(ctx context.Context, id, displayName string, approvedHosts []string, allowPrivate bool) error
	// Remove appends calendar.source_removed and deletes the secret.
	Remove(ctx context.Context, id string) error
	// Sync syncs one source now. A failed fetch is recorded in the source's
	// last_error and is not an error here.
	Sync(ctx context.Context, id string) error
}

// ErrNotFound is returned by [Calendars] for an unknown source id (404).
var ErrNotFound = errors.New("sources: not found")

// InvalidError is a request the user must correct (422). Its message never
// contains a secret.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Invalid returns an [*InvalidError].
func Invalid(msg string) error { return &InvalidError{Msg: msg} }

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
	// AllowPrivate lets the source's own host resolve to a private address
	// (a self-hosted CalDAV server on the LAN); off by default.
	AllowPrivate bool `json:"allow_private,omitempty" doc:"The source's own host may resolve to a private (RFC 1918/ULA) address"`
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
	AllowPrivate  *bool     `json:"allow_private,omitempty" doc:"When present, sets whether the source's own host may resolve to a private address"`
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

// ListedRepo adds the currently verified parent for the repository settings list.
type ListedRepo struct {
	model.Repo
	MainRepoID string `json:"main_repo_id,omitempty"`
	MainRoot   string `json:"main_root,omitempty"`
}

// ReposOutput lists repos.
type ReposOutput struct {
	Body []ListedRepo
}

// RepoOutput is one repo.
type RepoOutput struct {
	Body model.Repo
}

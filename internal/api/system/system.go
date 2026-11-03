// Package system is the integrations/system/settings API slice (contract
// C4; handlers owned by WP J, PLAN.md §8.1, §9, §11.4, §12). Until the
// handlers land every operation returns 501.
package system

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"tally/internal/api/apitypes"
	"tally/internal/claudeplugin"
	"tally/internal/events"
	"tally/internal/model"
)

// Deps are the handler dependencies; WP J adds fields here.
type Deps struct {
	// Updates backs POST /api/system/update/* (Phase 3: the update
	// service, internal/update.Service). Nil leaves them 501 stubs.
	Updates Updater
}

// ErrUpdateConflict marks Updater errors that are a 409: busy, nothing to
// apply, no previous binary. (This package cannot import internal/update,
// which imports internal/app; the composition root's adapter wraps them.)
var ErrUpdateConflict = errors.New("update conflict")

// Updater is the self-update service (internal/update.Service behind the
// composition root's adapter). A disabled update source is not an error.
type Updater interface {
	Status() apitypes.UpdateStatus
	Check(ctx context.Context) (apitypes.UpdateStatus, error)
	Apply(ctx context.Context) (apitypes.UpdateStatus, error)
	Rollback(ctx context.Context) (apitypes.UpdateStatus, error)
}

// Register registers the slice's operations on api.
func Register(api huma.API, d Deps) {
	h := &handlers{d: d}
	integ := []string{apitypes.TagIntegrations}
	sys := []string{apitypes.TagSystem}
	set := []string{apitypes.TagSettings}

	huma.Register(api, huma.Operation{OperationID: "getClaudeIntegration", Method: http.MethodGet, Path: "/api/integrations/claude", Tags: integ,
		Summary: "Claude plugin status (PLAN.md §11.4)"}, h.getClaudeIntegration)
	huma.Register(api, huma.Operation{OperationID: "installClaudePlugin", Method: http.MethodPost, Path: "/api/integrations/claude/install", Tags: integ,
		Summary: "Install the Claude plugin through the claude CLI", Errors: []int{409, 424}}, h.installClaudePlugin)
	huma.Register(api, huma.Operation{OperationID: "repairClaudePlugin", Method: http.MethodPost, Path: "/api/integrations/claude/repair", Tags: integ,
		Summary: "Re-render, re-add the marketplace, reinstall and enable", Errors: []int{409, 424}}, h.repairClaudePlugin)
	huma.Register(api, huma.Operation{OperationID: "uninstallClaudePlugin", Method: http.MethodPost, Path: "/api/integrations/claude/uninstall", Tags: integ,
		Summary: "Uninstall the Claude plugin", Errors: []int{409, 424}}, h.uninstallClaudePlugin)
	huma.Register(api, huma.Operation{OperationID: "setTranscriptRetention", Method: http.MethodPost, Path: "/api/integrations/claude/retention", Tags: integ,
		Summary: "Set Claude's cleanupPeriodDays (backs up settings.json)", Errors: []int{400, 422}}, h.setTranscriptRetention)

	huma.Register(api, huma.Operation{OperationID: "getSystem", Method: http.MethodGet, Path: "/api/system", Tags: sys,
		Summary: "Version, update status, data directory, database and backups"}, h.getSystem)
	huma.Register(api, huma.Operation{OperationID: "checkUpdate", Method: http.MethodPost, Path: "/api/system/update/check", Tags: sys,
		Summary: "Check the update source now"}, h.checkUpdate)
	huma.Register(api, huma.Operation{OperationID: "applyUpdate", Method: http.MethodPost, Path: "/api/system/update/apply", Tags: sys, DefaultStatus: http.StatusAccepted,
		Summary: "Download, verify and apply the available update", Errors: []int{409}}, h.applyUpdate)
	huma.Register(api, huma.Operation{OperationID: "rollbackUpdate", Method: http.MethodPost, Path: "/api/system/update/rollback", Tags: sys, DefaultStatus: http.StatusAccepted,
		Summary: "Roll back to the previous binary", Errors: []int{409}}, h.rollbackUpdate)
	huma.Register(api, huma.Operation{OperationID: "rebuildProjections", Method: http.MethodPost, Path: "/api/system/rebuild", Tags: sys,
		Summary: "Rebuild projections from the event log", Errors: []int{404, 409}}, h.rebuildProjections)
	huma.Register(api, huma.Operation{OperationID: "purgeBlobs", Method: http.MethodPost, Path: "/api/system/purge", Tags: sys,
		Summary: "Purge prompt/command blobs per retention", Errors: []int{400}}, h.purgeBlobs)
	huma.Register(api, huma.Operation{OperationID: "createBackup", Method: http.MethodPost, Path: "/api/system/backup", Tags: sys, DefaultStatus: http.StatusCreated,
		Summary: "Take a database backup now"}, h.createBackup)
	huma.Register(api, huma.Operation{OperationID: "listEvents", Method: http.MethodGet, Path: "/api/events", Tags: sys,
		Summary: "Audit log: events after a seq"}, h.listEvents)

	huma.Register(api, huma.Operation{OperationID: "getSettings", Method: http.MethodGet, Path: "/api/settings", Tags: set,
		Summary: "Get all settings"}, h.getSettings)
	huma.Register(api, huma.Operation{OperationID: "putSettings", Method: http.MethodPut, Path: "/api/settings", Tags: set,
		Summary: "Replace settings (validated; one settings.changed per changed key)", Errors: []int{400, 422}}, h.putSettings)
}

type handlers struct{ d Deps }

// ClaudeStatusOutput is the Claude integration status.
type ClaudeStatusOutput struct {
	Body claudeplugin.Status
}

// RetentionBody sets cleanupPeriodDays; Confirm must be true (explicit
// user confirmation, PLAN.md §7.2).
type RetentionBody struct {
	CleanupPeriodDays int  `json:"cleanup_period_days" minimum:"1"`
	Confirm           bool `json:"confirm"`
}

// RetentionInput is the setTranscriptRetention request.
type RetentionInput struct {
	Body RetentionBody
}

// BackupInfo describes one backup file.
type BackupInfo struct {
	Path      string    `json:"path"`
	Reason    string    `json:"reason" enum:"daily,pre-migrate,manual,rollback"`
	CreatedAt time.Time `json:"created_at"`
	SizeBytes int64     `json:"size_bytes"`
}

// SystemInfo is the System page model.
type SystemInfo struct {
	Version       string                `json:"version"`
	Commit        string                `json:"commit"`
	BuildDate     string                `json:"build_date"`
	OS            string                `json:"os"`
	Arch          string                `json:"arch"`
	DataDir       string                `json:"data_dir"`
	DBSizeBytes   int64                 `json:"db_size_bytes"`
	SchemaVersion int64                 `json:"schema_version"`
	EventCount    int64                 `json:"event_count"`
	SpoolBacklog  int                   `json:"spool_backlog" doc:"Files waiting in spool/incoming"`
	Quarantined   int                   `json:"quarantined" doc:"Files in spool/quarantine"`
	Update        apitypes.UpdateStatus `json:"update"`
	Backups       []BackupInfo          `json:"backups"`
	StartedAt     time.Time             `json:"started_at"`
}

// SystemOutput is the getSystem response.
type SystemOutput struct {
	Body SystemInfo
}

// UpdateOutput is the update status response.
type UpdateOutput struct {
	Body apitypes.UpdateStatus
}

// RebuildBody selects one projection, or all when empty.
type RebuildBody struct {
	Projection string `json:"projection,omitempty"`
}

// RebuildInput is the rebuildProjections request.
type RebuildInput struct {
	Body *RebuildBody
}

// RebuildResult reports a rebuild.
type RebuildResult struct {
	Projections []string `json:"projections"`
	Events      int64    `json:"events" doc:"Events replayed"`
	Skipped     int64    `json:"skipped" doc:"Events of unknown types or versions"`
	DurationMS  int64    `json:"duration_ms"`
}

// RebuildOutput is the rebuildProjections response.
type RebuildOutput struct {
	Body RebuildResult
}

// PurgeBody selects blobs to purge. Empty fields apply prompt_retention_days
// to every text blob kind (store.TextBlobKinds).
type PurgeBody struct {
	Kind   string           `json:"kind,omitempty" enum:"prompt,command,last_assistant_message,error,error_details,compact_summary,custom_instructions"`
	Before *model.LocalDate `json:"before,omitempty"`
}

// PurgeInput is the purgeBlobs request.
type PurgeInput struct {
	Body *PurgeBody
}

// PurgeResult reports a purge.
type PurgeResult struct {
	Deleted int64 `json:"deleted"`
	Bytes   int64 `json:"bytes"`
}

// PurgeOutput is the purgeBlobs response.
type PurgeOutput struct {
	Body PurgeResult
}

// BackupOutput is the createBackup response.
type BackupOutput struct {
	Body BackupInfo
}

// EventsInput pages through the event log.
type EventsInput struct {
	AfterSeq int64 `query:"after_seq" minimum:"0" doc:"Return events with seq > after_seq"`
	Limit    int   `query:"limit" minimum:"1" maximum:"1000" default:"100"`
}

// EventsPage is one page of the audit log. Free text is never inlined;
// events reference blobs by id.
type EventsPage struct {
	Events       []events.Envelope `json:"events"`
	NextAfterSeq int64             `json:"next_after_seq" doc:"Pass as after_seq for the next page"`
}

// EventsOutput is the listEvents response.
type EventsOutput struct {
	Body EventsPage
}

// SettingsOutput is the settings response.
type SettingsOutput struct {
	Body model.Settings
}

// SettingsInput is the putSettings request.
type SettingsInput struct {
	Body model.Settings
}

func (h *handlers) getClaudeIntegration(context.Context, *struct{}) (*ClaudeStatusOutput, error) {
	return nil, apitypes.NotImplemented("getClaudeIntegration")
}

func (h *handlers) installClaudePlugin(context.Context, *struct{}) (*ClaudeStatusOutput, error) {
	return nil, apitypes.NotImplemented("installClaudePlugin")
}

func (h *handlers) repairClaudePlugin(context.Context, *struct{}) (*ClaudeStatusOutput, error) {
	return nil, apitypes.NotImplemented("repairClaudePlugin")
}

func (h *handlers) uninstallClaudePlugin(context.Context, *struct{}) (*ClaudeStatusOutput, error) {
	return nil, apitypes.NotImplemented("uninstallClaudePlugin")
}

func (h *handlers) setTranscriptRetention(context.Context, *RetentionInput) (*ClaudeStatusOutput, error) {
	return nil, apitypes.NotImplemented("setTranscriptRetention")
}

func (h *handlers) getSystem(context.Context, *struct{}) (*SystemOutput, error) {
	return nil, apitypes.NotImplemented("getSystem")
}

// The update handlers are wired in Phase 3 (WP G's service, G.md §9).
func (h *handlers) checkUpdate(ctx context.Context, _ *struct{}) (*UpdateOutput, error) {
	if h.d.Updates == nil {
		return nil, apitypes.NotImplemented("checkUpdate")
	}
	return updateResult(h.d.Updates.Check(ctx))
}

func (h *handlers) applyUpdate(ctx context.Context, _ *struct{}) (*UpdateOutput, error) {
	if h.d.Updates == nil {
		return nil, apitypes.NotImplemented("applyUpdate")
	}
	return updateResult(h.d.Updates.Apply(ctx))
}

func (h *handlers) rollbackUpdate(ctx context.Context, _ *struct{}) (*UpdateOutput, error) {
	if h.d.Updates == nil {
		return nil, apitypes.NotImplemented("rollbackUpdate")
	}
	return updateResult(h.d.Updates.Rollback(ctx))
}

// updateResult maps the update service's outcome: [ErrUpdateConflict] is a
// 409; any other error (a failed check, a refused signature) is in the
// returned status's error field with a 200, so the System page shows it.
func updateResult(st apitypes.UpdateStatus, err error) (*UpdateOutput, error) {
	switch {
	case err == nil:
		return &UpdateOutput{Body: st}, nil
	case errors.Is(err, ErrUpdateConflict):
		return nil, huma.Error409Conflict(err.Error())
	}
	if st.Error == "" {
		st.Error = err.Error()
	}
	return &UpdateOutput{Body: st}, nil
}

func (h *handlers) rebuildProjections(context.Context, *RebuildInput) (*RebuildOutput, error) {
	return nil, apitypes.NotImplemented("rebuildProjections")
}

func (h *handlers) purgeBlobs(context.Context, *PurgeInput) (*PurgeOutput, error) {
	return nil, apitypes.NotImplemented("purgeBlobs")
}

func (h *handlers) createBackup(context.Context, *struct{}) (*BackupOutput, error) {
	return nil, apitypes.NotImplemented("createBackup")
}

func (h *handlers) listEvents(context.Context, *EventsInput) (*EventsOutput, error) {
	return nil, apitypes.NotImplemented("listEvents")
}

func (h *handlers) getSettings(context.Context, *struct{}) (*SettingsOutput, error) {
	return nil, apitypes.NotImplemented("getSettings")
}

func (h *handlers) putSettings(context.Context, *SettingsInput) (*SettingsOutput, error) {
	return nil, apitypes.NotImplemented("putSettings")
}

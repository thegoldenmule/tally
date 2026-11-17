// Package system is the integrations/system/settings API slice (contract
// C4; handlers owned by WP J, PLAN.md §8.1, §9, §11.4, §12). Until the
// handlers land every operation returns 501.
package system

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

// Deps are the handler dependencies. A nil dependency leaves the operations
// that need it as 501 stubs (spec generation builds the API with Deps{}).
type Deps struct {
	// Updates backs POST /api/system/update/* (Phase 3: the update
	// service, internal/update.Service).
	Updates Updater
	// Plugin backs /api/integrations/claude* (the daemon's plugin manager).
	Plugin claudeplugin.Manager
	// Codex backs /api/integrations/codex* (the Codex reader's counters and
	// the codex CLI wrapper, behind the composition root's adapter,
	// internal/api/system/codexsvc).
	Codex Codex
	// Store backs the system operations and /api/events (store.DB).
	Store Store
	// Settings loads the effective settings (daymodel.Builder.Settings).
	Settings func(ctx context.Context) (model.Settings, error)
	// UpdateSource is the build's default update.source (the default a null resets to).
	UpdateSource string
	// Paths is the data directory layout.
	Paths runtime.Paths
	// Build is the running binary's metadata.
	Build Build
	// StartedAt is when the daemon started.
	StartedAt time.Time
	// Doctor runs `tally doctor`'s checks in the daemon.
	Doctor func(ctx context.Context) (DoctorReport, error)
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Build is the binary's version metadata.
type Build struct {
	Version, Commit, Date string
}

// Store is the part of store.DB the system operations use.
type Store interface {
	Append(ctx context.Context, drafts []events.Draft) ([]events.Envelope, error)
	// Command runs fn atomically (read projections, decide, append).
	Command(ctx context.Context, fn func(ctx context.Context, tx store.Tx) ([]events.Draft, error)) ([]events.Envelope, error)
	ReadAfter(ctx context.Context, afterSeq int64, limit int) ([]events.Envelope, error)
	MaxSeq(ctx context.Context) (int64, error)
	// Backup writes a consistent copy of the database to dest.
	Backup(ctx context.Context, dest string) error
	// Rebuild replays the log into the named projections (all when empty).
	Rebuild(ctx context.Context, names ...string) ([]string, error)
	PurgeBlobs(ctx context.Context, kind store.BlobKind, before time.Time) (int64, error)
	// LastPurge is the last recorded purge (nil when none).
	LastPurge() (*store.PurgeRecord, error)
	// ReadDB is the read connection pool (schema version, blob sizes).
	ReadDB() *sql.DB
	// Skipped counts events the projectors skipped since start.
	Skipped() map[projections.SkipKey]int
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

	huma.Register(api, huma.Operation{OperationID: "getCodexIntegration", Method: http.MethodGet, Path: "/api/integrations/codex", Tags: integ,
		Summary: "Codex session reader status and MCP registration (docs/CODEX-PLAN.md §3.6)"}, h.getCodexIntegration)
	huma.Register(api, huma.Operation{OperationID: "setCodexMCP", Method: http.MethodPost, Path: "/api/integrations/codex/mcp", Tags: integ,
		Summary: "Register or remove tally's MCP server in Codex (codex mcp add|remove)", Errors: []int{409, 424}}, h.setCodexMCP)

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
		Summary: "Purge free-text blobs (and rollback backups) created before an instant", Errors: []int{400, 422}}, h.purgeBlobs)
	huma.Register(api, huma.Operation{OperationID: "createBackup", Method: http.MethodPost, Path: "/api/system/backup", Tags: sys, DefaultStatus: http.StatusCreated,
		Summary: "Take a database backup now"}, h.createBackup)
	huma.Register(api, huma.Operation{OperationID: "runDoctor", Method: http.MethodGet, Path: "/api/system/doctor", Tags: sys,
		Summary: "Run tally doctor's checks inside the daemon"}, h.runDoctor)
	huma.Register(api, huma.Operation{OperationID: "listEvents", Method: http.MethodGet, Path: "/api/events", Tags: sys,
		Summary: "Audit log: events after a seq"}, h.listEvents)

	huma.Register(api, huma.Operation{OperationID: "getSettings", Method: http.MethodGet, Path: "/api/settings", Tags: set,
		Summary: "Get all settings"}, h.getSettings)
	huma.Register(api, huma.Operation{OperationID: "putSettings", Method: http.MethodPut, Path: "/api/settings", Tags: set,
		Summary: "Replace settings (validated; one settings.changed per changed key)", Errors: []int{400, 422}}, h.putSettings)
}

type handlers struct {
	d Deps
	// pluginMu serialises the plugin actions: a second click while one runs
	// is a 409, not a second claude CLI process fighting the first.
	pluginMu sync.Mutex
	// rebuildMu: one projection rebuild at a time.
	rebuildMu sync.Mutex
	// codexMu serialises the Codex MCP actions (a second click is a 409).
	codexMu sync.Mutex
}

// ManualCommands are what the user runs themselves when the claude CLI is
// missing (PLAN.md §11.2).
type ManualCommands struct {
	Install   []string `json:"install"`
	Repair    []string `json:"repair"`
	Uninstall []string `json:"uninstall"`
}

// ClaudeIntegration is claudeplugin.Status (the shape of `tally claude
// status --json`) plus the manual fallback commands.
type ClaudeIntegration struct {
	claudeplugin.Status
	ManualCommands ManualCommands `json:"manual_commands"`
}

// ClaudeStatusOutput is the Claude integration status.
type ClaudeStatusOutput struct {
	Body ClaudeIntegration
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

// SystemInfo is the model of Settings → System.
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
	// LastPurge is the audit record of the last purge (explicit, or a
	// retention pass that deleted something), when there was one.
	LastPurge *store.PurgeRecord `json:"last_purge,omitempty" doc:"The last purge: when, what started it, the cutoff, kinds and counts (never text)"`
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

// PurgeBody selects blobs to purge. Before is required: a free-text blob
// created before that instant is deleted (callers turn a local date into an
// instant with the timezone setting; the UI uses now minus the retention).
// A Before more than store.PurgeClockSkew in the future is a 422. An empty
// Kind means every text blob kind (store.TextBlobKinds; the enum lists the
// same names). Whatever the kind, rollback artifacts in the backups
// directory from before the cutoff are deleted too
// (store.PruneRollbackArtifacts): they hold text of every kind.
type PurgeBody struct {
	Kind   string    `json:"kind,omitempty" enum:"prompt,command,last_assistant_message,error,error_details,compact_summary,custom_instructions,hook_payload"`
	Before time.Time `json:"before" doc:"RFC 3339 instant, not in the future; blobs created before it are purged"`
}

// PurgeInput is the purgeBlobs request.
type PurgeInput struct {
	Body PurgeBody
}

// PurgeResult reports a purge.
type PurgeResult struct {
	Deleted   int64 `json:"deleted"`
	Bytes     int64 `json:"bytes"`
	Artifacts int   `json:"artifacts" doc:"rollback-* and failed-* backup files deleted"`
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
	Body SettingsBody
}

// SettingsBody is the settings document plus read-only facts the daemon
// derives from it (WP P5-time, additive).
type SettingsBody struct {
	model.Settings
	// ResolvedTimezone is the IANA zone the daemon computes days in: the
	// timezone setting, or for "system" the zone engine.ResolveZone finds.
	// It is empty when that zone is unknown (GET /api/days answers 409).
	// PUT ignores it.
	ResolvedTimezone string `json:"resolved_timezone" doc:"The IANA zone days are computed in (the timezone setting, or the system zone for \"system\"); empty when the system zone is unknown. Read-only."`
}

// settingsBody adds the derived facts to s.
func settingsBody(s model.Settings) SettingsBody {
	b := SettingsBody{Settings: s}
	if loc, err := engine.ResolveZone(s.Timezone); err == nil {
		b.ResolvedTimezone = loc.String()
	}
	return b
}

// SettingsInput is the putSettings request.
type SettingsInput struct {
	Body SettingsPatch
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
// returned status's error field with a 200, so Settings → System shows it.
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

package events

// System and integration event types (PLAN.md §5.3).
const (
	TypeSystemDaemonStarted     = "system.daemon_started"
	TypeSystemUpdated           = "system.updated"
	TypeSystemMigrated          = "system.migrated"
	TypeSystemBackupCreated     = "system.backup_created"
	TypeClaudePluginRendered    = "integration.claude_plugin_rendered"
	TypeClaudePluginInstalled   = "integration.claude_plugin_installed"
	TypeClaudePluginUninstalled = "integration.claude_plugin_uninstalled"
	TypeClaudeStatusChanged     = "integration.claude_status_changed"
)

// SystemDaemonStartedV1 is appended at every daemon start.
type SystemDaemonStartedV1 struct {
	Version string `json:"version"`
}

// SystemUpdatedV1 records a binary switch. RolledBack is true when the
// switch was a rollback (PLAN.md §12.3 step 4).
type SystemUpdatedV1 struct {
	From       string `json:"from"`
	To         string `json:"to"`
	RolledBack bool   `json:"rolled_back,omitempty"`
}

// SystemMigratedV1 records a schema migration (goose versions).
type SystemMigratedV1 struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// SystemBackupCreatedV1 records a backup file.
type SystemBackupCreatedV1 struct {
	Path   string `json:"path"`
	Reason string `json:"reason,omitempty" doc:"daily|pre-migrate|manual"`
}

// ClaudePluginRenderedV1: the generated marketplace was rendered (§11.1).
type ClaudePluginRenderedV1 struct {
	Version string `json:"version"`
	Path    string `json:"path"`
}

// ClaudePluginInstalledV1: `claude plugin install` succeeded (§11.2).
type ClaudePluginInstalledV1 struct {
	Version    string `json:"version"`
	Scope      string `json:"scope"`
	CLIVersion string `json:"cli_version"`
}

// ClaudePluginUninstalledV1: the plugin was uninstalled.
type ClaudePluginUninstalledV1 struct{}

// ClaudeStatusChangedV1 is a compact snapshot of the Claude integration
// status (claudeplugin.Status), emitted only when it changes.
type ClaudeStatusChangedV1 struct {
	Health          string   `json:"health" enum:"ok,degraded,broken"`
	CLIFound        bool     `json:"cli_found"`
	CLIVersion      string   `json:"cli_version,omitempty"`
	Installed       bool     `json:"installed"`
	Enabled         bool     `json:"enabled"`
	FolderVersion   string   `json:"folder_version,omitempty"`
	RenderedVersion string   `json:"rendered_version,omitempty"`
	Errors          []string `json:"errors,omitempty"`
	PolicyBlockers  []string `json:"policy_blockers,omitempty"`
}

func init() {
	sys := WithCategory(CategorySystem)
	s := WithStream(SystemStream)
	ci := WithStream(ClaudeIntegrationStream)
	Register[SystemDaemonStartedV1](TypeSystemDaemonStarted, 1, sys, s, WithDoc("The daemon started."))
	Register[SystemUpdatedV1](TypeSystemUpdated, 1, sys, s, WithDoc("The binary was updated or rolled back."))
	Register[SystemMigratedV1](TypeSystemMigrated, 1, sys, s, WithDoc("Database migrations ran."))
	Register[SystemBackupCreatedV1](TypeSystemBackupCreated, 1, sys, s, WithDoc("A database backup was written."))
	Register[ClaudePluginRenderedV1](TypeClaudePluginRendered, 1, sys, ci, WithDoc("The Claude plugin marketplace was rendered to disk."))
	Register[ClaudePluginInstalledV1](TypeClaudePluginInstalled, 1, sys, ci, WithDoc("The Claude plugin was installed through the claude CLI."))
	Register[ClaudePluginUninstalledV1](TypeClaudePluginUninstalled, 1, sys, ci, WithDoc("The Claude plugin was uninstalled."))
	Register[ClaudeStatusChangedV1](TypeClaudeStatusChanged, 1, sys, ci, WithDoc("The Claude integration status changed (emitted only on change)."))
}

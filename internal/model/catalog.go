package model

import (
	"path/filepath"

	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"time"
)

// Client is a catalog client (PLAN.md §5.3 client.*). ExternalRefs maps an
// exporter name to its id, for example {"bizinta": "…"} (PLAN.md §18).
type Client struct {
	ID              string            `json:"id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
}

// Project is a catalog project. Internal non-billable work (admin, learning) is
// an ordinary project with BillableDefault=false.
type Project struct {
	ID              string            `json:"id"`
	ClientID        string            `json:"client_id,omitempty"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
}

// Task is a catalog task within a project.
type Task struct {
	ID              string            `json:"id"`
	ProjectID       string            `json:"project_id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
}

// Catalog is the full client/project/task catalog.
type Catalog struct {
	Clients  []Client  `json:"clients"`
	Projects []Project `json:"projects"`
	Tasks    []Task    `json:"tasks"`
}

// RuleMatchKind selects what a rule matches (PLAN.md §6.4).
type RuleMatchKind string

// RuleMatchKind values.
const (
	MatchRepo               RuleMatchKind = "repo"
	MatchBranchRegex        RuleMatchKind = "branch_regex"
	MatchPathGlob           RuleMatchKind = "path_glob"
	MatchCalendarTitleRegex RuleMatchKind = "calendar_title_regex"
	MatchCalendarOrganizer  RuleMatchKind = "calendar_organizer"
	MatchDir                RuleMatchKind = "dir"
)

// RuleMatch is the condition of a rule. Value depends on Kind:
//   - repo: a repo id ([RepoIDForRoot]), not a path;
//   - branch_regex, calendar_title_regex: a Go regular expression;
//   - path_glob: a slash-separated glob matched against touched file paths;
//   - calendar_organizer: an organizer email (case-insensitive);
//   - dir: a directory path; matches activity at or below it (cleaned, slash-separated).
type RuleMatch struct {
	Kind  RuleMatchKind `json:"kind" enum:"repo,branch_regex,path_glob,calendar_title_regex,calendar_organizer,dir"`
	Value string        `json:"value"`
	// RepoID optionally scopes branch/path rules to one repo.
	RepoID string `json:"repo_id,omitempty"`
}

// RuleThen is the mapping a matching rule applies.
type RuleThen struct {
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id,omitempty"`
	// Billable overrides the project's default when set.
	Billable            *bool  `json:"billable,omitempty"`
	DescriptionTemplate string `json:"description_template,omitempty"`
}

// Rule maps evidence to a project. Rules are evaluated in descending Priority;
// the first match wins; equal priorities that both match are a configuration
// error shown in the UI (PLAN.md §6.4).
type Rule struct {
	ID       string    `json:"id"`
	Priority int       `json:"priority"`
	Enabled  bool      `json:"enabled"`
	Match    RuleMatch `json:"match"`
	Then     RuleThen  `json:"then"`
}

// Repo is a git repository discovered from hook events (PLAN.md §5.3 repo.discovered).
type Repo struct {
	ID        string    `json:"id" doc:"Stable repository ID, retained when a symlinked root acquires its physical spelling"`
	Root      string    `json:"root"`
	RemoteURL string    `json:"remote_url,omitempty"`
	Name      string    `json:"name"`
	UserEmail string    `json:"user_email,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Ignored   bool      `json:"ignored"`
}

// RepoIDForRoot returns the stable repo id for a repository root: the first 16
// hex characters of SHA-256 over the cleaned, slash-separated path. The repo
// event stream uses the ID established at capture. New repositories use the
// physical root. Existing repositories retain the ID of their original root.
func RepoIDForRoot(root string) string {
	return gitmeta.RepoIDForRoot(root)
}

// RepoIDForRecordedRoot is the compatibility fallback for legacy Codex
// events with a root but no ID. Interpret drive paths independently of the
// host that replays the log.
func RepoIDForRecordedRoot(root string) string {
	return gitmeta.RepoIDForRecordedRoot(root)
}

// DirKey is the attribution key for activity outside any git repo
// (PLAN.md §6.1 step 1): "dir:" + the cleaned, slash-separated path.
func DirKey(dir string) string {
	return "dir:" + filepath.ToSlash(filepath.Clean(dir))
}

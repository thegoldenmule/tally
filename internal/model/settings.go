package model

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ParallelAttribution decides who gets overlapping Claude time (PLAN.md §6.1 step 2).
type ParallelAttribution string

// ParallelAttribution values.
const (
	AttributionLastPrompt ParallelAttribution = "last_prompt"
	AttributionSplitEven  ParallelAttribution = "split_even"
	AttributionLongest    ParallelAttribution = "longest"
)

// MeetingPrecedence decides overlaps between meetings and Claude attention
// (PLAN.md §6.1 step 4).
type MeetingPrecedence string

// MeetingPrecedence values.
const (
	MeetingOverClaude MeetingPrecedence = "meeting_over_claude"
	ClaudeOverMeeting MeetingPrecedence = "claude_over_meeting"
	MeetingConflict   MeetingPrecedence = "conflict"
)

// UpdateChannel is the release channel (PLAN.md §12.1).
type UpdateChannel string

// UpdateChannel values.
const (
	ChannelStable UpdateChannel = "stable"
	ChannelBeta   UpdateChannel = "beta"
)

// TimezoneSystem is the default [Settings.Timezone]: use the OS time zone.
const TimezoneSystem = "system"

// UpdateSourceOff disables update checks (PLAN.md §12.1).
const UpdateSourceOff = "off"

// RetainForever is the [Settings.PromptRetentionDays] value that never purges
// prompt and command blobs (Appendix B: "0 (don't store) – ∞").
const RetainForever = -1

// GridMinuteOptions are the allowed values of [Settings.GridMinutes].
var GridMinuteOptions = []int{5, 6, 10, 15, 30, 60}

// WorkHours holds local work ranges per weekday. A day without ranges is not a
// work day. Gaps are only reported inside work hours (PLAN.md §6.1 step 9).
type WorkHours struct {
	Mon []ClockRange `json:"mon"`
	Tue []ClockRange `json:"tue"`
	Wed []ClockRange `json:"wed"`
	Thu []ClockRange `json:"thu"`
	Fri []ClockRange `json:"fri"`
	Sat []ClockRange `json:"sat"`
	Sun []ClockRange `json:"sun"`
}

// For returns the ranges for weekday wd.
func (w WorkHours) For(wd time.Weekday) []ClockRange {
	switch wd {
	case time.Monday:
		return w.Mon
	case time.Tuesday:
		return w.Tue
	case time.Wednesday:
		return w.Wed
	case time.Thursday:
		return w.Thu
	case time.Friday:
		return w.Fri
	case time.Saturday:
		return w.Sat
	default:
		return w.Sun
	}
}

// IdentitySettings holds the user's identities.
type IdentitySettings struct {
	// Emails are used for git --author filters and calendar RSVP matching, in
	// addition to each repo's `git config user.email` (PLAN.md §7.4).
	Emails []string `json:"emails" doc:"Extra emails for git --author and calendar RSVP matching"`
}

// UpdateSettings configures self-update (PLAN.md §12.1).
type UpdateSettings struct {
	// Source is github://owner/repo, https://host/path/, file:///abs/dir or off.
	// The default is the build's DefaultSource, which is "off" in dev builds.
	Source        string        `json:"source" doc:"github://owner/repo | https://host/path/ | file:///abs/dir | off"`
	Channel       UpdateChannel `json:"channel" enum:"stable,beta"`
	CheckInterval Duration      `json:"check_interval" doc:"1h–7d"`
}

// ServerSettings configures the local HTTP server (PLAN.md §10.2).
type ServerSettings struct {
	PreferredPort int `json:"preferred_port" minimum:"1024" maximum:"65535"`
}

// BackupSettings configures daily backups (PLAN.md §5.5).
type BackupSettings struct {
	DailyKeep int `json:"daily_keep" minimum:"1" maximum:"60"`
}

// MCPSettings configures `tally mcp`, the MCP server the Claude plugin
// declares (docs/MCP-PLAN.md §3, §6).
type MCPSettings struct {
	// Enabled lets the user's Claude read and edit the timesheet through
	// MCP. On by default: installing the Claude plugin is the consent. When
	// off, the plugin does not declare the server and the server refuses
	// every tool except status.
	Enabled bool `json:"enabled" doc:"Let Claude read and edit the timesheet through MCP (tally mcp)"`
}

// CodexSettings configures the Codex session-file reader, the
// codex-sessions service (docs/CODEX-PLAN.md §3.1, §3.6).
type CodexSettings struct {
	// Enabled reads Codex CLI session files as activity. On by default:
	// the reader needs no install step and stores text like the Claude
	// hooks do (prompt_retention_days).
	Enabled bool `json:"enabled" doc:"Read Codex CLI session files (<codex home>/sessions) as activity"`
	// Home replaces $CODEX_HOME (else ~/.codex) as the Codex home whose
	// sessions/ and archived_sessions/ are read. Empty means the default.
	Home string `json:"home" doc:"Codex home to read instead of $CODEX_HOME or ~/.codex; empty = default"`
}

// ConflictSettings controls automatic resolution of competing claims.
type ConflictSettings struct {
	PreferClient bool `json:"prefer_client" default:"true" doc:"Prefer billable work for a catalog client over overlapping internal work before applying meeting precedence"`
}

// Settings holds every user setting in PLAN.md Appendix B. The JSON shape
// nests dotted keys: "update.source" is {"update": {"source": …}}. The
// settings.changed event uses the dotted key names listed in [SettingKeys].
type Settings struct {
	GridMinutes         int                 `json:"grid_minutes" enum:"5,6,10,15,30,60" doc:"Snap grid in minutes"`
	MinCellFill         float64             `json:"min_cell_fill" minimum:"0.1" maximum:"1" doc:"Fraction of a cell the winner must cover"`
	LeadIn              Duration            `json:"lead_in" doc:"Time before a prompt counted as engaged (0–10m)"`
	TailAfterStop       Duration            `json:"tail_after_stop" doc:"Time after Stop counted as engaged (0–15m)"`
	IdleThreshold       Duration            `json:"idle_threshold" doc:"Bridge gaps shorter than this between turns (2–60m)"`
	MaxUnattendedTurn   Duration            `json:"max_unattended_turn" doc:"Limit for turns without continuous attended activity through a recorded end (5m–4h)"`
	ParallelAttribution ParallelAttribution `json:"parallel_attribution" enum:"last_prompt,split_even,longest"`
	MeetingPrecedence   MeetingPrecedence   `json:"meeting_precedence" enum:"meeting_over_claude,claude_over_meeting,conflict"`
	Conflicts           ConflictSettings    `json:"conflicts"`
	CountTentative      bool                `json:"count_tentative" doc:"Count tentative meetings (low confidence)"`
	WeeklyGoalHours     float64             `json:"weekly_goal_hours" minimum:"1" maximum:"168" doc:"Weekly time target in hours for the day view"`
	WorkHours           WorkHours           `json:"work_hours"`
	Timezone            string              `json:"timezone" doc:"IANA zone name or \"system\""`
	ReviewTime          ClockTime           `json:"review_time" doc:"Local time the day becomes ready for review, HH:MM"`
	TicketRegex         string              `json:"ticket_regex" doc:"Regex that extracts ticket ids from branch names"`
	Identity            IdentitySettings    `json:"identity"`
	DescriptionTemplate string              `json:"description_template" doc:"Template for proposal descriptions (PLAN.md §6.5)"`
	PromptRetentionDays int                 `json:"prompt_retention_days" minimum:"-1" doc:"Days to keep prompt/command blobs; 0 = don't store, -1 = forever"`
	CalendarPoll        Duration            `json:"calendar_poll" doc:"Calendar poll interval (5m–1h)"`
	GitScan             Duration            `json:"git_scan" doc:"Git scan interval (5m–1h)"`
	Update              UpdateSettings      `json:"update"`
	Server              ServerSettings      `json:"server"`
	Backups             BackupSettings      `json:"backups"`
	MCP                 MCPSettings         `json:"mcp"`
	Codex               CodexSettings       `json:"codex"`
}

// DefaultWorkHours is Mon–Fri 08:00–18:00.
func DefaultWorkHours() WorkHours {
	day := func() []ClockRange { return []ClockRange{{Start: "08:00", End: "18:00"}} }
	return WorkHours{Mon: day(), Tue: day(), Wed: day(), Thu: day(), Fri: day(), Sat: []ClockRange{}, Sun: []ClockRange{}}
}

// DefaultSettings returns the Appendix B defaults. updateSource is the build's
// baked-in DefaultSource (PLAN.md §12.5); pass [UpdateSourceOff] in dev builds
// and tests.
func DefaultSettings(updateSource string) Settings {
	if updateSource == "" {
		updateSource = UpdateSourceOff
	}
	return Settings{
		GridMinutes:         15,
		MinCellFill:         0.34,
		LeadIn:              Duration(2 * time.Minute),
		TailAfterStop:       Duration(3 * time.Minute),
		IdleThreshold:       Duration(10 * time.Minute),
		MaxUnattendedTurn:   Duration(30 * time.Minute),
		ParallelAttribution: AttributionLastPrompt,
		MeetingPrecedence:   MeetingOverClaude,
		Conflicts:           ConflictSettings{PreferClient: true},
		CountTentative:      true,
		WeeklyGoalHours:     40,
		WorkHours:           DefaultWorkHours(),
		Timezone:            TimezoneSystem,
		ReviewTime:          "17:30",
		TicketRegex:         `[A-Z][A-Z0-9]+-\d+`,
		Identity:            IdentitySettings{Emails: []string{}},
		DescriptionTemplate: "{repo} · {branch_ticket|branch} — {top_commit_subjects|top_paths}",
		PromptRetentionDays: 90,
		CalendarPoll:        Duration(10 * time.Minute),
		GitScan:             Duration(15 * time.Minute),
		Update: UpdateSettings{
			Source:        updateSource,
			Channel:       ChannelStable,
			CheckInterval: Duration(24 * time.Hour),
		},
		Server:  ServerSettings{PreferredPort: 47615},
		Backups: BackupSettings{DailyKeep: 7},
		MCP:     MCPSettings{Enabled: true},
		Codex:   CodexSettings{Enabled: true},
	}
}

// SettingKeys lists every setting key in Appendix B order, using the dotted
// names carried by the settings.changed event.
var SettingKeys = []string{
	"grid_minutes", "min_cell_fill", "lead_in", "tail_after_stop", "idle_threshold",
	"max_unattended_turn", "parallel_attribution", "meeting_precedence", "conflicts.prefer_client", "count_tentative",
	"weekly_goal_hours", "work_hours", "timezone", "review_time", "ticket_regex", "identity.emails",
	"description_template", "prompt_retention_days", "calendar_poll", "git_scan",
	"update.source", "update.channel", "update.check_interval", "server.preferred_port",
	"backups.daily_keep", "mcp.enabled", "codex.enabled", "codex.home",
}

// Validate checks every setting against the ranges in Appendix B and returns
// all problems at once (joined with [errors.Join]). Time zone names are
// checked with [time.LoadLocation].
func (s Settings) Validate() error {
	var errs []error
	bad := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, args...)))
	}
	durRange := func(key string, d Duration, lo, hi time.Duration) {
		if d.Std() < lo || d.Std() > hi {
			bad(key, "%s is outside %s–%s", d, Duration(lo), Duration(hi))
		}
	}
	if !slices.Contains(GridMinuteOptions, s.GridMinutes) {
		bad("grid_minutes", "%d is not one of %v", s.GridMinutes, GridMinuteOptions)
	}
	if s.WeeklyGoalHours < 1 || s.WeeklyGoalHours > 168 {
		bad("weekly_goal_hours", "%v is outside 1–168", s.WeeklyGoalHours)
	}
	if s.MinCellFill < 0.1 || s.MinCellFill > 1.0 {
		bad("min_cell_fill", "%v is outside 0.1–1.0", s.MinCellFill)
	}
	durRange("lead_in", s.LeadIn, 0, 10*time.Minute)
	durRange("tail_after_stop", s.TailAfterStop, 0, 15*time.Minute)
	durRange("idle_threshold", s.IdleThreshold, 2*time.Minute, 60*time.Minute)
	durRange("max_unattended_turn", s.MaxUnattendedTurn, 5*time.Minute, 4*time.Hour)
	switch s.ParallelAttribution {
	case AttributionLastPrompt, AttributionSplitEven, AttributionLongest:
	default:
		bad("parallel_attribution", "unknown value %q", s.ParallelAttribution)
	}
	switch s.MeetingPrecedence {
	case MeetingOverClaude, ClaudeOverMeeting, MeetingConflict:
	default:
		bad("meeting_precedence", "unknown value %q", s.MeetingPrecedence)
	}
	for _, wd := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		prevEnd := -1
		for _, r := range s.WorkHours.For(wd) {
			a, errA := r.Start.Minutes()
			b, errB := r.End.Minutes()
			switch {
			case errA != nil || errB != nil || a == 24*60:
				bad("work_hours", "%s: invalid range %s–%s", wd, r.Start, r.End)
			case a >= b:
				bad("work_hours", "%s: range %s–%s is empty or reversed", wd, r.Start, r.End)
			case a < prevEnd:
				bad("work_hours", "%s: ranges overlap or are unsorted at %s", wd, r.Start)
			default:
				prevEnd = b
			}
		}
	}
	if s.Timezone != TimezoneSystem {
		if s.Timezone == "" || s.Timezone == "Local" {
			bad("timezone", "must be an IANA name or %q", TimezoneSystem)
		} else if _, err := time.LoadLocation(s.Timezone); err != nil {
			bad("timezone", "unknown IANA zone %q", s.Timezone)
		}
	}
	if m, err := s.ReviewTime.Minutes(); err != nil || m >= 24*60 {
		bad("review_time", "%q is not a valid HH:MM", s.ReviewTime)
	}
	if _, err := regexp.Compile(s.TicketRegex); err != nil {
		bad("ticket_regex", "%v", err)
	}
	for _, e := range s.Identity.Emails {
		if !strings.Contains(e, "@") || strings.ContainsAny(e, " \t\r\n") {
			bad("identity.emails", "%q is not an email address", e)
		}
	}
	if strings.TrimSpace(s.DescriptionTemplate) == "" {
		bad("description_template", "must not be empty")
	}
	if s.PromptRetentionDays < RetainForever {
		bad("prompt_retention_days", "%d is invalid (0 = don't store, -1 = forever)", s.PromptRetentionDays)
	}
	durRange("calendar_poll", s.CalendarPoll, 5*time.Minute, time.Hour)
	durRange("git_scan", s.GitScan, 5*time.Minute, time.Hour)
	if err := validateUpdateSource(s.Update.Source); err != nil {
		bad("update.source", "%v", err)
	}
	switch s.Update.Channel {
	case ChannelStable, ChannelBeta:
	default:
		bad("update.channel", "unknown value %q", s.Update.Channel)
	}
	durRange("update.check_interval", s.Update.CheckInterval, time.Hour, 7*24*time.Hour)
	if s.Server.PreferredPort < 1024 || s.Server.PreferredPort > 65535 {
		bad("server.preferred_port", "%d is outside 1024–65535", s.Server.PreferredPort)
	}
	if s.Backups.DailyKeep < 1 || s.Backups.DailyKeep > 60 {
		bad("backups.daily_keep", "%d is outside 1–60", s.Backups.DailyKeep)
	}
	if h := s.Codex.Home; h != "" && (!filepath.IsAbs(h) || strings.HasPrefix(h, `\\`) || strings.HasPrefix(h, "//")) {
		bad("codex.home", "%q must be an absolute local path, or empty for $CODEX_HOME or ~/.codex", h)
	}
	return errors.Join(errs...)
}

func validateUpdateSource(src string) error {
	if src == UpdateSourceOff {
		return nil
	}
	u, err := url.Parse(src)
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "github":
		parts := strings.Split(strings.Trim(u.Host+u.Path, "/"), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("%q: want github://owner/repo", src)
		}
	case "https":
		if u.Host == "" {
			return fmt.Errorf("%q: missing host", src)
		}
	case "file":
		if u.Path == "" {
			return fmt.Errorf("%q: missing path", src)
		}
	default:
		return fmt.Errorf("%q: scheme must be github, https or file (or the value off)", src)
	}
	return nil
}

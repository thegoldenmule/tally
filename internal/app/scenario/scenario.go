// Package scenario loads the C5 day scenarios (testdata/fixtures/days, see
// its README) and turns their non-hook inputs into events, so the Phase 3
// end-to-end tests can build a real database the way the daemon would:
// Seed appends settings, catalog, rules, entries, gap marks, dismissals,
// ignored conflicts, suspended intervals, calendar occurrences,
// repo.discovered events and the scenario's codex/*.json lines
// (codex.rollout_seen, as the Codex session-file reader would append them);
// the scenario's spool/*.json records are ingested by the real spool
// ingester.
//
// It is test support shared by the integration tests of internal/app and
// cmd; the daemon itself never imports it.
package scenario

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Scenario is one day scenario directory.
type Scenario struct {
	Dir      string
	Name     string          `json:"name"`
	Date     model.LocalDate `json:"date"`
	Timezone string          `json:"timezone"`
	// SettingsPatch is the RFC 7386 merge patch over DefaultSettings("off").
	SettingsPatch json.RawMessage `json:"settings"`
	Expected      string          `json:"expected"`

	// Settings are the effective settings.
	Settings model.Settings `json:"-"`
	// Inputs is inputs.json.
	Inputs model.Inputs `json:"-"`
	// Extra is extra.json.
	Extra Extra `json:"-"`
}

// Extra is extra.json: the scenario's non-hook inputs.
type Extra struct {
	Meetings  []model.CalendarOccurrence `json:"meetings"`
	Commits   []model.Commit             `json:"commits"`
	Entries   []model.Entry              `json:"entries"`
	GapMarks  []model.GapMark            `json:"gap_marks"`
	Rules     []model.Rule               `json:"rules"`
	Catalog   model.Catalog              `json:"catalog"`
	Suspended []model.Interval           `json:"suspended"`
}

// Root returns testdata/fixtures/days, found by walking up from the
// working directory (tests run in their package directory).
func Root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(dir, "testdata", "fixtures", "days")
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("scenario: testdata/fixtures/days not found above the working directory")
		}
		dir = parent
	}
}

// All loads every scenario under root, sorted by name.
func All(root string) ([]Scenario, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []Scenario
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		sc, err := Load(filepath.Join(root, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, nil
}

// Load reads one scenario directory.
func Load(dir string) (Scenario, error) {
	sc := Scenario{Dir: dir}
	if err := readJSON(filepath.Join(dir, "scenario.json"), &sc); err != nil {
		return sc, err
	}
	if err := readJSON(filepath.Join(dir, "inputs.json"), &sc.Inputs); err != nil {
		return sc, err
	}
	if err := readJSON(filepath.Join(dir, "extra.json"), &sc.Extra); err != nil {
		return sc, err
	}
	s, err := EffectiveSettings(sc.SettingsPatch)
	if err != nil {
		return sc, fmt.Errorf("scenario %s: %w", sc.Name, err)
	}
	sc.Settings = s
	return sc, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// SpoolFiles returns the scenario's spool record paths in order.
func (sc Scenario) SpoolFiles() ([]string, error) {
	files, err := filepath.Glob(filepath.Join(sc.Dir, "spool", "*.json"))
	sort.Strings(files)
	return files, err
}

// ExpectedJSON returns expected.json (the golden DayModel).
func (sc Scenario) ExpectedJSON() ([]byte, error) {
	return os.ReadFile(filepath.Join(sc.Dir, "expected.json"))
}

// EffectiveSettings applies patch to DefaultSettings("off") (the README rule).
func EffectiveSettings(patch json.RawMessage) (model.Settings, error) {
	doc, err := defaultsDoc()
	if err != nil {
		return model.Settings{}, err
	}
	var p any
	if len(patch) > 0 {
		if err := json.Unmarshal(patch, &p); err != nil {
			return model.Settings{}, err
		}
	}
	merged, err := json.Marshal(mergePatch(doc, p))
	if err != nil {
		return model.Settings{}, err
	}
	var s model.Settings
	dec := json.NewDecoder(bytes.NewReader(merged))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return model.Settings{}, err
	}
	return s, s.Validate()
}

func defaultsDoc() (map[string]any, error) {
	b, err := json.Marshal(model.DefaultSettings(model.UpdateSourceOff))
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	return doc, json.Unmarshal(b, &doc)
}

func mergePatch(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		if patch == nil {
			return target
		}
		return patch
	}
	tm, ok := target.(map[string]any)
	if !ok {
		tm = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(tm, k)
			continue
		}
		tm[k] = mergePatch(tm[k], v)
	}
	return tm
}

// at returns the value at a dotted settings key in a settings JSON document.
func at(doc map[string]any, key string) any {
	var cur any = doc
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

// Drafts returns the events that put the scenario's non-hook inputs into a
// store, as the daemon's commands and sensors would have: one
// settings.changed per setting that differs from the defaults, the
// catalog, rules, entries, gap marks, dismissals and ignored conflicts of
// the day, suspended intervals, a calendar source per meeting source with
// its occurrences, and repo.discovered for each repo in inputs.json (with
// the fixture's remote URL and email, which the ingester could not read
// from the fixture's non-existent repositories), plus git.commit_seen for
// each commit, as the git scanner (WP K) would append them.
func (sc Scenario) Drafts() ([]events.Draft, error) {
	var out []events.Draft
	at0 := sc.Date.Start(time.UTC).Add(-48 * time.Hour) // before any hook record
	add := func(stream string, data any, when time.Time, src events.Source) error {
		d, err := events.NewDraft(stream, data, events.Meta{OccurredAt: when.UTC(), Source: src, Actor: events.ActorUser})
		if err != nil {
			return fmt.Errorf("scenario %s: %s: %w", sc.Name, stream, err)
		}
		out = append(out, d)
		return nil
	}

	// Settings.
	def, err := defaultsDoc()
	if err != nil {
		return nil, err
	}
	effJSON, err := json.Marshal(sc.Settings)
	if err != nil {
		return nil, err
	}
	var eff map[string]any
	if err := json.Unmarshal(effJSON, &eff); err != nil {
		return nil, err
	}
	for _, key := range model.SettingKeys {
		v := at(eff, key)
		dv, _ := json.Marshal(at(def, key))
		ev, _ := json.Marshal(v)
		if bytes.Equal(dv, ev) {
			continue
		}
		if err := add(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: ev}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}

	// Catalog and rules.
	c := sc.Inputs.Catalog
	for _, x := range c.Clients {
		if err := add(events.CatalogStream(x.ID), events.ClientCreatedV1{Code: x.Code, Name: x.Name, BillableDefault: x.BillableDefault, ExternalRefs: x.ExternalRefs}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}
	for _, x := range c.Projects {
		if err := add(events.CatalogStream(x.ID), events.ProjectCreatedV1{ClientID: x.ClientID, Code: x.Code, Name: x.Name, BillableDefault: x.BillableDefault, ExternalRefs: x.ExternalRefs}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}
	for _, x := range c.Tasks {
		if err := add(events.CatalogStream(x.ID), events.TaskCreatedV1{ProjectID: x.ProjectID, Code: x.Code, Name: x.Name, BillableDefault: x.BillableDefault, ExternalRefs: x.ExternalRefs}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}
	for _, r := range sc.Inputs.Rules {
		if err := add(events.RuleStream(r.ID), events.RuleCreatedV1{Rule: r}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}

	// Entries, gap marks, dismissed proposals, ignored conflicts.
	for _, e := range sc.Inputs.Entries {
		if err := add(events.EntryStream(e.ID), events.EntryCreatedV1{Date: e.Date, Start: e.Start, End: e.End, ProjectID: e.ProjectID,
			TaskID: e.TaskID, Description: e.Description, Billable: e.Billable, Origin: e.Origin}, e.End, events.SourceUser); err != nil {
			return nil, err
		}
	}
	for _, g := range sc.Inputs.GapMarks {
		if err := add(events.DayStream(g.Date), events.GapMarkedV1{GapID: g.GapID, Start: g.Start, End: g.End, Kind: g.Kind}, g.End, events.SourceUser); err != nil {
			return nil, err
		}
	}
	if ids := sc.Inputs.DismissedProposalIDs; len(ids) > 0 {
		if err := add(events.DayStream(sc.Date), events.ProposalDismissedV1{ProposalIDs: ids}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}
	for _, id := range sc.Inputs.IgnoredConflictIDs {
		if err := add(events.DayStream(sc.Date), events.ConflictIgnoredV1{ConflictID: id}, at0, events.SourceUser); err != nil {
			return nil, err
		}
	}

	// Sensors: suspended intervals, calendar, repos.
	for _, s := range sc.Inputs.Suspended {
		if err := add(events.SystemStream, events.SystemSuspendedV1{Start: s.Start, End: s.End}, s.End, events.SourceSystem); err != nil {
			return nil, err
		}
	}
	var sources []string
	for _, m := range sc.Inputs.Meetings {
		if !slices.Contains(sources, m.SourceID) {
			sources = append(sources, m.SourceID)
			if err := add(events.CalendarStream(m.SourceID), events.CalendarSourceAddedV1{Kind: model.CalendarICSFile,
				DisplayName: "fixture", SecretRef: "fixture:" + m.SourceID}, at0, events.SourceUser); err != nil {
				return nil, err
			}
		}
		if err := add(events.CalendarStream(m.SourceID), events.CalendarEventUpsertedV1{CalendarOccurrence: m}, at0, events.SourceCalendar); err != nil {
			return nil, err
		}
	}
	for _, r := range sc.Inputs.Repos {
		if err := add(events.RepoStream(r.ID), events.RepoDiscoveredV1{Root: r.Root, RemoteURL: r.RemoteURL, Name: r.Name, UserEmail: r.UserEmail},
			r.FirstSeen, events.SourceHook); err != nil {
			return nil, err
		}
	}
	for _, l := range sc.Inputs.WorktreeLinks {
		stream := events.RepoStream(l.WorktreeRepoID)
		if err := add(stream, events.RepoWorktreeLinkedV1{WorktreeRepoID: l.WorktreeRepoID, MainRepoID: l.MainRepoID, MainRoot: l.MainRoot, CheckoutRoot: l.CheckoutRoot, At: l.From}, l.From, events.SourceGit); err != nil {
			return nil, err
		}
		if l.Until != nil {
			if err := add(stream, events.RepoWorktreeUnlinkedV1{WorktreeRepoID: l.WorktreeRepoID, At: *l.Until}, *l.Until, events.SourceGit); err != nil {
				return nil, err
			}
		}
	}
	for _, c := range sc.Inputs.Commits {
		if err := add(events.RepoStream(c.RepoID), events.GitCommitSeenV1{Commit: c}, c.AuthorTime, events.SourceGit); err != nil {
			return nil, err
		}
	}

	// Codex lines, as the session-file reader appends them.
	recs, err := sc.CodexRecords()
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		d, err := events.NewDraft(events.CodexStream(r.Data.RootThreadID), r.Data,
			events.Meta{ID: r.ID, OccurredAt: r.OccurredAt.UTC(), Source: r.Source})
		if err != nil {
			return nil, fmt.Errorf("scenario %s: codex %s: %w", sc.Name, r.ID, err)
		}
		out = append(out, d)
	}
	return out, nil
}

// CodexRecord is one codex/NNN.json file of a scenario: a codex.rollout_seen
// event as the Codex session-file reader appends it (written by the engine's
// fixture generator).
type CodexRecord struct {
	ID         string                    `json:"id"`
	OccurredAt time.Time                 `json:"occurred_at"`
	Source     events.Source             `json:"source"`
	Data       events.CodexRolloutSeenV1 `json:"data"`
}

// CodexRecords returns the scenario's Codex lines in file order (none for
// most scenarios).
func (sc Scenario) CodexRecords() ([]CodexRecord, error) {
	files, err := filepath.Glob(filepath.Join(sc.Dir, "codex", "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	out := make([]CodexRecord, 0, len(files))
	for _, f := range files {
		var r CodexRecord
		if err := readJSON(f, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Zone loads the scenario's time zone.
func (sc Scenario) Zone() (*time.Location, error) { return time.LoadLocation(sc.Timezone) }

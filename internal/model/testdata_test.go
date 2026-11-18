package model

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/spool"
)

const (
	vectorsDir = "../../testdata/vectors/intervals"
	daysDir    = "../../testdata/fixtures/days"
)

// vectorOps is the set of operations documented in testdata/vectors/intervals/README.md.
var vectorOps = []string{"union", "intersect", "subtract", "split", "merge", "snap", "grid", "day_bounds", "split_days", "sweep"}

type vectorFile struct {
	Format      int    `json:"format"`
	Description string `json:"description"`
	Cases       []struct {
		Name string          `json:"name"`
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
		Want json.RawMessage `json:"want"`
	} `json:"cases"`
}

// decodeStrict decodes path into v, rejecting unknown fields and trailing data.
func decodeStrict(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if dec.More() {
		t.Fatalf("%s: trailing data", path)
	}
}

// TestIntervalVectorsFormat checks the shape of the shared C5 interval vectors.
// Their values are checked by the Go and TS interval implementations.
func TestIntervalVectorsFormat(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(vectorsDir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no vector files (%v)", err)
	}
	total := 0
	for _, f := range files {
		var vf vectorFile
		decodeStrict(t, f, &vf)
		if vf.Format != 1 {
			t.Errorf("%s: format %d, want 1", f, vf.Format)
		}
		if vf.Description == "" {
			t.Errorf("%s: missing description", f)
		}
		seen := map[string]bool{}
		for _, c := range vf.Cases {
			if c.Name == "" || seen[c.Name] {
				t.Errorf("%s: empty or duplicate case name %q", f, c.Name)
			}
			seen[c.Name] = true
			if !slices.Contains(vectorOps, c.Op) {
				t.Errorf("%s/%s: unknown op %q", f, c.Name, c.Op)
			}
			if len(c.Args) == 0 || c.Args[0] != '{' || len(c.Want) == 0 {
				t.Errorf("%s/%s: args must be an object and want must be present", f, c.Name)
			}
		}
		total += len(vf.Cases)
	}
	if total < 40 {
		t.Fatalf("%d vector cases, want >= 40", total)
	}
}

type scenarioFile struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Date        LocalDate       `json:"date"`
	Timezone    string          `json:"timezone"`
	Settings    json.RawMessage `json:"settings"`
	Expected    string          `json:"expected"`
}

type extraFile struct {
	WorktreeLinks []WorktreeLink       `json:"worktree_links,omitempty"`
	Meetings      []CalendarOccurrence `json:"meetings"`
	Commits       []Commit             `json:"commits"`
	Entries       []Entry              `json:"entries"`
	GapMarks      []GapMark            `json:"gap_marks"`
	Rules         []Rule               `json:"rules"`
	Catalog       Catalog              `json:"catalog"`
	Suspended     []Interval           `json:"suspended"`
}

// TestDayFixtures checks every C5 day scenario: strict decoding of each file
// into the model types, valid effective settings, and valid C1 spool records.
func TestDayFixtures(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join(daysDir, "*", "scenario.json"))
	if err != nil || len(dirs) < 3 {
		t.Fatalf("want >= 3 day scenarios, got %d (%v)", len(dirs), err)
	}
	for _, sf := range dirs {
		dir := filepath.Dir(sf)
		t.Run(filepath.Base(dir), func(t *testing.T) {
			var sc scenarioFile
			decodeStrict(t, sf, &sc)
			if sc.Name != filepath.Base(dir) {
				t.Errorf("name %q does not match directory", sc.Name)
			}
			if _, err := time.LoadLocation(sc.Timezone); err != nil {
				t.Fatalf("timezone: %v", err)
			}
			settings := effectiveSettings(t, sc.Settings)
			if err := settings.Validate(); err != nil {
				t.Fatalf("effective settings: %v", err)
			}
			if settings.Timezone != TimezoneSystem && settings.Timezone != sc.Timezone {
				t.Errorf("settings.timezone %q != scenario timezone %q", settings.Timezone, sc.Timezone)
			}
			switch sc.Expected {
			case "pending":
			case "golden":
				var golden DayModel
				decodeStrict(t, filepath.Join(dir, "expected.json"), &golden)
			default:
				t.Errorf("expected = %q, want pending or golden", sc.Expected)
			}

			var extra extraFile
			decodeStrict(t, filepath.Join(dir, "extra.json"), &extra)
			var in Inputs
			decodeStrict(t, filepath.Join(dir, "inputs.json"), &in)
			for name, pair := range map[string][2]any{
				"meetings": {extra.Meetings, in.Meetings}, "commits": {extra.Commits, in.Commits},
				"entries": {extra.Entries, in.Entries}, "gap_marks": {extra.GapMarks, in.GapMarks},
				"rules": {extra.Rules, in.Rules}, "catalog": {extra.Catalog, in.Catalog},
				"suspended":      {extra.Suspended, in.Suspended},
				"worktree_links": {extra.WorktreeLinks, in.WorktreeLinks},
			} {
				a, _ := json.Marshal(pair[0])
				b, _ := json.Marshal(pair[1])
				if !bytes.Equal(a, b) {
					t.Errorf("inputs.%s differs from extra.json", name)
				}
			}

			var sample DayModel
			decodeStrict(t, filepath.Join(dir, "daymodel.sample.json"), &sample)
			if sample.Date != sc.Date {
				t.Errorf("sample date %s, want %s", sample.Date, sc.Date)
			}
			want, _ := json.Marshal(settings)
			got, _ := json.Marshal(sample.Settings)
			if !bytes.Equal(want, got) {
				t.Errorf("sample settings differ from effective settings:\n got %s\nwant %s", got, want)
			}

			checkSpool(t, dir, len(in.Turns))
		})
	}
}

// codexFile is a codex/NNN.json record of a day scenario: one
// codex.rollout_seen event (internal/engine/fixturecodex_test.go). Only the
// fields these checks read are decoded.
type codexFile struct {
	ID         string    `json:"id"`
	OccurredAt time.Time `json:"occurred_at"`
	Source     string    `json:"source"`
	Data       struct {
		Kind           string    `json:"kind"`
		RootThreadID   string    `json:"root_thread_id"`
		ParentThreadID string    `json:"parent_thread_id"`
		Trigger        string    `json:"trigger"`
		At             time.Time `json:"at"`
	} `json:"data"`
}

// checkCodex checks a scenario's Codex lines: ids unique, ULID time == at,
// at == occurred_at, a root thread id on each, in time order. It returns
// the number of user turns (root turn_started with trigger user or none).
func checkCodex(t *testing.T, dir string) (files, turns int) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "codex", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	var prev time.Time
	ids := map[string]bool{}
	for _, f := range paths {
		var c codexFile
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &c); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
		if c.Data.At.Before(prev) || c.Data.RootThreadID == "" || ids[c.ID] || !c.Data.At.Equal(c.OccurredAt) || c.Source != "rollout" {
			t.Errorf("codex/%s: bad record %+v", filepath.Base(f), c)
		}
		prev, ids[c.ID] = c.Data.At, true
		if ms, ok := ulidMillis(c.ID); !ok || ms != c.Data.At.UnixMilli() {
			t.Errorf("codex/%s: ULID time %d != at %d", filepath.Base(f), ms, c.Data.At.UnixMilli())
		}
		if c.Data.Kind == "turn_started" && c.Data.ParentThreadID == "" && (c.Data.Trigger == "" || c.Data.Trigger == "user") {
			turns++
		}
	}
	return len(paths), turns
}

// checkSpool parses every spool record of a scenario and checks ordering, id
// uniqueness, ULID time == received_at, and one turn per UserPromptSubmit
// (plus one per Codex user turn). A scenario may have Codex lines only.
func checkSpool(t *testing.T, dir string, turns int) {
	t.Helper()
	codexFiles, codexTurns := checkCodex(t, dir)
	files, err := filepath.Glob(filepath.Join(dir, "spool", "*.json"))
	if err != nil || len(files)+codexFiles == 0 {
		t.Fatalf("no spool records (%v)", err)
	}
	slices.Sort(files)
	var prev time.Time
	ids := map[string]bool{}
	prompts := codexTurns
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r, err := spool.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
		if r.ReceivedAt.Before(prev) {
			t.Errorf("%s: received_at goes backwards", filepath.Base(f))
		}
		prev = r.ReceivedAt
		if ids[r.ID] {
			t.Errorf("%s: duplicate id %s", filepath.Base(f), r.ID)
		}
		ids[r.ID] = true
		if ms, ok := ulidMillis(r.ID); !ok || ms != r.ReceivedAt.UnixMilli() {
			t.Errorf("%s: ULID time %d != received_at %d", filepath.Base(f), ms, r.ReceivedAt.UnixMilli())
		}
		h, err := r.Header()
		if err != nil {
			t.Fatal(err)
		}
		if h.HookEventName == "UserPromptSubmit" {
			prompts++
		}
	}
	if prompts != turns {
		t.Errorf("%d UserPromptSubmit records but %d turns in inputs.json", prompts, turns)
	}
}

// ulidMillis decodes the 48-bit millisecond timestamp of a ULID.
func ulidMillis(id string) (int64, bool) {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	if len(id) != 26 {
		return 0, false
	}
	var ms int64
	for _, c := range id[:10] {
		i := strings.IndexRune(alphabet, c)
		if i < 0 {
			return 0, false
		}
		ms = ms<<5 | int64(i)
	}
	return ms, true
}

// effectiveSettings applies an RFC 7386 merge patch to DefaultSettings("off").
func effectiveSettings(t *testing.T, patch json.RawMessage) Settings {
	t.Helper()
	base, err := json.Marshal(DefaultSettings(UpdateSourceOff))
	if err != nil {
		t.Fatal(err)
	}
	var doc, p any
	if err := json.Unmarshal(base, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(patch, &p); err != nil {
		t.Fatalf("settings patch: %v", err)
	}
	merged, err := json.Marshal(mergePatch(doc, p))
	if err != nil {
		t.Fatal(err)
	}
	var s Settings
	dec := json.NewDecoder(bytes.NewReader(merged))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("settings patch produces invalid settings: %v", err)
	}
	return s
}

func mergePatch(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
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

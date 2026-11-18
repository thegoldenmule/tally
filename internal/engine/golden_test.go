package engine

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "time/tzdata" // fixtures use IANA zones a bare Windows runner lacks

	"github.com/thegoldenmule/tally/internal/model"
)

var update = flag.Bool("update", false, "rewrite testdata/fixtures/days/*/expected.json (and flip scenario.json to golden)")

const daysDir = "../../testdata/fixtures/days"

// handMadeSamples are the C5 scenarios whose daymodel.sample.json is the
// illustrative sample from Phase 1. Every other scenario's sample is a copy
// of its golden expected.json.
var handMadeSamples = map[string]bool{"single-repo": true, "two-parallel-repos": true, "meeting-overlap": true}

type scenario struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Date        model.LocalDate `json:"date"`
	Timezone    string          `json:"timezone"`
	Settings    json.RawMessage `json:"settings"`
	Expected    string          `json:"expected"`
}

type loaded struct {
	dir      string
	sc       scenario
	loc      *time.Location
	in       model.Inputs
	settings model.Settings
}

func readJSON(t testing.TB, path string, v any) {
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
}

func loadScenarios(t testing.TB) []loaded {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(daysDir, "*", "scenario.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenarios (%v)", err)
	}
	var out []loaded
	for _, f := range files {
		l := loaded{dir: filepath.Dir(f)}
		readJSON(t, f, &l.sc)
		readJSON(t, filepath.Join(l.dir, "inputs.json"), &l.in)
		loc, err := time.LoadLocation(l.sc.Timezone)
		if err != nil {
			t.Fatal(err)
		}
		l.loc = loc
		l.settings = effectiveSettings(t, l.sc.Settings)
		out = append(out, l)
	}
	return out
}

// marshal renders a DayModel exactly as expected.json stores it.
func marshal(t testing.TB, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestGolden compares Propose on every day scenario with its golden
// expected.json (PLAN.md §16). Run with -update to regenerate.
func TestGolden(t *testing.T) {
	scs := loadScenarios(t)
	if len(scs) < 13 {
		t.Errorf("%d day scenarios, want >= 13 (the 3 C5 scenarios + at least 10)", len(scs))
	}
	for _, l := range scs {
		t.Run(l.sc.Name, func(t *testing.T) {
			got := marshal(t, Propose(l.sc.Date, l.loc, l.in, l.settings))
			exp := filepath.Join(l.dir, "expected.json")
			if *update {
				if err := os.WriteFile(exp, got, 0o644); err != nil {
					t.Fatal(err)
				}
				if !handMadeSamples[l.sc.Name] {
					if err := os.WriteFile(filepath.Join(l.dir, "daymodel.sample.json"), got, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if l.sc.Expected != "golden" {
					sf := filepath.Join(l.dir, "scenario.json")
					data, err := os.ReadFile(sf)
					if err != nil {
						t.Fatal(err)
					}
					data = []byte(strings.Replace(string(data), `"expected": "pending"`, `"expected": "golden"`, 1))
					if err := os.WriteFile(sf, data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return
			}
			if l.sc.Expected != "golden" {
				t.Fatalf("scenario.json expected = %q; run go test ./internal/engine -update", l.sc.Expected)
			}
			want, err := os.ReadFile(exp)
			if err != nil {
				t.Fatal(err)
			}
			want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")) // Windows checkouts with autocrlf
			if !bytes.Equal(got, want) {
				t.Errorf("DayModel differs from %s; diff it with -update and git diff\n%s", exp, firstDiff(got, want))
			}
		})
	}
}

func TestGoldenConflictIDs(t *testing.T) {
	for _, l := range loadScenarios(t) {
		t.Run(l.sc.Name, func(t *testing.T) {
			var expected model.DayModel
			readJSON(t, filepath.Join(l.dir, "expected.json"), &expected)
			got := Propose(l.sc.Date, l.loc, l.in, l.settings).Conflicts
			if len(got) != len(expected.Conflicts) {
				t.Fatalf("got %d conflicts, want %d", len(got), len(expected.Conflicts))
			}
			for i, want := range expected.Conflicts {
				if got[i].ID != want.ID {
					t.Errorf("conflict %d (%s): got ID %s, want %s", i, want.Kind, got[i].ID, want.ID)
				}
			}
		})
	}
}

func firstDiff(a, b []byte) string {
	al, bl := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			return "line " + strconv.Itoa(i+1) + ":\n got " + al[i] + "\nwant " + bl[i]
		}
	}
	return "lengths differ: got " + strconv.Itoa(len(al)) + " lines, want " + strconv.Itoa(len(bl))
}

// effectiveSettings applies an RFC 7386 merge patch to DefaultSettings("off"),
// as testdata/fixtures/days/README.md specifies.
func effectiveSettings(t testing.TB, patch json.RawMessage) model.Settings {
	t.Helper()
	base, err := json.Marshal(model.DefaultSettings(model.UpdateSourceOff))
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
	var s model.Settings
	dec := json.NewDecoder(bytes.NewReader(merged))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("settings: %v", err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("settings: %v", err)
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

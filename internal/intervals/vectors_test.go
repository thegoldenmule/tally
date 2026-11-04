package intervals

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	_ "time/tzdata" // the vectors use zones that a bare Windows runner lacks

	"github.com/thegoldenmule/tally/internal/model"
)

const vectorsDir = "../../testdata/vectors/intervals"

type vectorCase struct {
	Name string          `json:"name"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
	Want json.RawMessage `json:"want"`
}

type vectorFile struct {
	Format      int          `json:"format"`
	Description string       `json:"description"`
	Cases       []vectorCase `json:"cases"`
}

// vInterval is the vector encoding of an interval: [start, end].
type vInterval [2]time.Time

func (v vInterval) iv() Interval { return Interval{Start: v[0], End: v[1]} }

func toIvs(vs []vInterval) []Interval {
	out := make([]Interval, len(vs))
	for i, v := range vs {
		out[i] = v.iv()
	}
	return out
}

func fromIvs(ivs []Interval) []vInterval {
	out := make([]vInterval, len(ivs))
	for i, iv := range ivs {
		out[i] = vInterval{iv.Start.UTC(), iv.End.UTC()}
	}
	return out
}

type vDuration time.Duration

func (d *vDuration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	*d = vDuration(v)
	return err
}

func decode(t *testing.T, raw json.RawMessage, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func loadTZ(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// run executes one vector case and returns the result in the vector encoding.
func run(t *testing.T, c vectorCase) any {
	t.Helper()
	switch c.Op {
	case "union":
		var a struct{ A []vInterval }
		decode(t, c.Args, &a)
		return fromIvs(Union(toIvs(a.A)))
	case "intersect", "subtract":
		var a struct{ A, B []vInterval }
		decode(t, c.Args, &a)
		if c.Op == "intersect" {
			return fromIvs(Intersect(toIvs(a.A), toIvs(a.B)))
		}
		return fromIvs(Subtract(toIvs(a.A), toIvs(a.B)))
	case "split":
		var a struct {
			Interval vInterval
			At       []time.Time
		}
		decode(t, c.Args, &a)
		return fromIvs(Split(a.Interval.iv(), a.At))
	case "merge":
		var a struct {
			A      []vInterval
			MaxGap vDuration `json:"max_gap"`
		}
		decode(t, c.Args, &a)
		return fromIvs(Merge(toIvs(a.A), time.Duration(a.MaxGap)))
	case "snap":
		var a struct {
			T           time.Time
			TZ          string
			GridMinutes int `json:"grid_minutes"`
			Mode        SnapMode
		}
		decode(t, c.Args, &a)
		return Snap(a.T, loadTZ(t, a.TZ), a.GridMinutes, a.Mode).UTC()
	case "grid":
		var a struct {
			TZ          string
			GridMinutes int `json:"grid_minutes"`
			Window      vInterval
		}
		decode(t, c.Args, &a)
		lines := Grid(loadTZ(t, a.TZ), a.GridMinutes, a.Window.iv())
		for i := range lines {
			lines[i] = lines[i].UTC()
		}
		return lines
	case "day_bounds":
		var a struct {
			Date model.LocalDate
			TZ   string
		}
		decode(t, c.Args, &a)
		b := DayBounds(a.Date, loadTZ(t, a.TZ))
		return vInterval{b.Start.UTC(), b.End.UTC()}
	case "split_days":
		var a struct {
			Interval vInterval
			TZ       string
		}
		decode(t, c.Args, &a)
		return fromIvs(SplitDays(a.Interval.iv(), loadTZ(t, a.TZ)))
	case "sweep":
		var a struct {
			Sets []struct {
				Key       string
				Intervals []vInterval
			}
		}
		decode(t, c.Args, &a)
		sets := make([]Set, len(a.Sets))
		for i, s := range a.Sets {
			sets[i] = Set{Key: s.Key, Intervals: toIvs(s.Intervals)}
		}
		segs := Sweep(sets)
		for i := range segs {
			segs[i].Start, segs[i].End = segs[i].Start.UTC(), segs[i].End.UTC()
		}
		return segs
	}
	t.Fatalf("unknown op %q", c.Op)
	return nil
}

// TestVectors runs every shared C5 interval vector (PLAN.md §6, §16).
func TestVectors(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(vectorsDir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no vector files (%v)", err)
	}
	total := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var vf vectorFile
		decode(t, data, &vf)
		if vf.Format != 1 {
			t.Fatalf("%s: format %d, want 1", f, vf.Format)
		}
		base := filepath.Base(f)
		for _, c := range vf.Cases {
			total++
			t.Run(base+"/"+c.Name, func(t *testing.T) {
				got := run(t, c)
				// Decode want into the same Go type as got and compare by value.
				want := reflect.New(reflect.TypeOf(got))
				if err := json.Unmarshal(c.Want, want.Interface()); err != nil {
					t.Fatalf("decode want: %v", err)
				}
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(want.Elem().Interface())
				if !bytes.Equal(gotJSON, wantJSON) {
					t.Errorf("%s %s\n got %s\nwant %s", c.Op, c.Args, gotJSON, wantJSON)
				}
			})
		}
	}
	if total < 40 {
		t.Fatalf("only %d vector cases", total)
	}
}

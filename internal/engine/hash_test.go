package engine

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

var (
	timeType = reflect.TypeFor[time.Time]()
	dateType = reflect.TypeFor[model.LocalDate]()
)

// fill sets every leaf of v to a non-zero value and gives every slice one
// element and every pointer and map a value.
func fill(v reflect.Value, n *int) {
	*n++
	switch {
	case v.Type() == timeType:
		v.Set(reflect.ValueOf(time.Date(2026, 11, 3, 15, 0, *n, 0, time.UTC)))
		return
	case v.Type() == dateType:
		v.Set(reflect.ValueOf(model.MustParseLocalDate("2026-11-03")))
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			fill(v.Field(i), n)
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), n)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), n)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("k"), reflect.ValueOf("v"))
	case reflect.String:
		v.SetString("s" + string(rune('a'+*n%26)))
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Bool:
		v.SetBool(true)
	default:
		panic("fill: unhandled kind " + v.Kind().String())
	}
}

// leaves calls visit with a mutator for every leaf field under v.
func leaves(v reflect.Value, path string, visit func(path string, mutate func())) {
	switch {
	case v.Type() == timeType:
		visit(path, func() { v.Set(reflect.ValueOf(v.Interface().(time.Time).Add(time.Second))) })
		return
	case v.Type() == dateType:
		visit(path, func() { v.Set(reflect.ValueOf(v.Interface().(model.LocalDate).AddDays(1))) })
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			leaves(v.Field(i), path+"."+v.Type().Field(i).Name, visit)
		}
	case reflect.Slice:
		leaves(v.Index(0), path+"[0]", visit)
	case reflect.Pointer:
		visit(path+"(nil)", func() { v.Set(reflect.Zero(v.Type())) })
		leaves(v.Elem(), path+"*", visit)
	case reflect.Map:
		visit(path, func() { v.SetMapIndex(reflect.ValueOf("k2"), reflect.ValueOf("v")) })
	case reflect.String:
		visit(path, func() { v.SetString(v.String() + "x") })
	case reflect.Int, reflect.Int64:
		visit(path, func() { v.SetInt(v.Int() + 1) })
	case reflect.Bool:
		visit(path, func() { v.SetBool(!v.Bool()) })
	}
}

// TestHasherCoversInputs mutates every leaf field of model.Inputs, one at a
// time, and requires InputsHash to change, so a field added to the model
// can never be left out of the cache key.
func TestHasherCoversInputs(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	s := model.DefaultSettings(model.UpdateSourceOff)
	inputs := func() model.Inputs {
		var in model.Inputs
		fill(reflect.ValueOf(&in).Elem(), new(int))
		// Keep the synthetic link inside a turn so its fields participate in the hash.
		t := in.Turns[0]
		link := &in.WorktreeLinks[0]
		link.WorktreeRepoID = t.Segments[0].RepoID
		link.From = t.PromptAt
		end := t.PromptAt.Add(time.Minute)
		link.Until = &end
		return in
	}
	in := inputs()
	base := InputsHash(day, time.UTC, in, s)
	count := 0
	var probe model.Inputs
	fill(reflect.ValueOf(&probe).Elem(), new(int))
	leaves(reflect.ValueOf(&probe).Elem(), "Inputs", func(path string, _ func()) {
		count++
		cp := inputs()
		var target func()
		leaves(reflect.ValueOf(&cp).Elem(), "Inputs", func(p string, m func()) {
			if p == path {
				target = m
			}
		})
		target()
		if InputsHash(day, time.UTC, cp, s) == base {
			t.Errorf("changing %s does not change InputsHash", path)
		}
	})
	if count < 100 {
		t.Fatalf("only %d leaves visited", count)
	}
	if InputsHash(day, time.UTC, in, s) != base {
		t.Fatal("InputsHash is not stable")
	}
	if InputsHash(day.AddDays(1), time.UTC, in, s) == base || InputsHash(day, time.Local, in, s) == base && time.Local.String() != "UTC" {
		t.Error("day and zone must be part of the hash")
	}
	s2 := s
	s2.GridMinutes = 30
	if InputsHash(day, time.UTC, in, s2) == base {
		t.Error("settings must be part of the hash")
	}
	if dm := Propose(day, time.UTC, in, s); dm.InputsHash != base {
		t.Errorf("DayModel.InputsHash %s != InputsHash %s", dm.InputsHash, base)
	}
}

// TestInputsHashIgnoresMCP: flipping the MCP switch leaves every day's
// inputs_hash alone (an open review tab's accept or approve must not turn
// stale), while any other setting still changes it.
func TestInputsHashIgnoresMCP(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	var in model.Inputs
	fill(reflect.ValueOf(&in).Elem(), new(int))
	on := model.DefaultSettings(model.UpdateSourceOff)
	if !on.MCP.Enabled {
		t.Fatal("default mcp.enabled is not true")
	}
	off := on
	off.MCP.Enabled = false
	if a, b := InputsHash(day, time.UTC, in, on), InputsHash(day, time.UTC, in, off); a != b {
		t.Errorf("mcp.enabled changed the inputs hash: %s vs %s", a, b)
	}
	// The codex reader settings are left out the same way.
	codex := on
	codex.Codex = model.CodexSettings{Enabled: false, Home: "/elsewhere/.codex"}
	if a, b := InputsHash(day, time.UTC, in, on), InputsHash(day, time.UTC, in, codex); a != b {
		t.Errorf("codex settings changed the inputs hash: %s vs %s", a, b)
	}
	other := on
	other.GridMinutes = 6
	if InputsHash(day, time.UTC, in, on) == InputsHash(day, time.UTC, in, other) {
		t.Error("grid_minutes no longer changes the inputs hash")
	}
	// The hashed JSON is the settings document without "mcp" and "codex", in field order.
	got, err := json.Marshal(hashedSettings{Settings: on})
	if err != nil {
		t.Fatal(err)
	}
	full, _ := json.Marshal(on)
	want := strings.Replace(string(full), `,"mcp":{"enabled":true},"codex":{"enabled":true,"home":""}`, "", 1)
	if string(got) != want || strings.Contains(string(got), `"mcp"`) || strings.Contains(string(got), `"codex"`) {
		t.Errorf("hashed settings\n%s\nwant\n%s", got, want)
	}
}

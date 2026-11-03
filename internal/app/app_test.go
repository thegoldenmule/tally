package app

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type svc struct {
	name     string
	log      *[]string
	startErr error
	stopErr  error
}

func (s svc) Name() string { return s.name }
func (s svc) Start(context.Context) error {
	*s.log = append(*s.log, "start "+s.name)
	return s.startErr
}
func (s svc) Stop(context.Context) error {
	*s.log = append(*s.log, "stop "+s.name)
	return s.stopErr
}

func TestRegistryOrder(t *testing.T) {
	var log []string
	r := NewRegistry()
	for _, n := range []string{"a", "b", "c"} {
		if err := r.Add(svc{name: n, log: &log}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Add(svc{name: "a", log: &log}); err == nil {
		t.Fatal("duplicate accepted")
	}
	ctx := context.Background()
	if err := r.StartAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(svc{name: "d", log: &log}); err == nil {
		t.Fatal("add while running accepted")
	}
	if err := r.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"start a", "start b", "start c", "stop c", "stop b", "stop a"}
	if !slices.Equal(log, want) {
		t.Fatalf("log %v", log)
	}
}

func TestStartFailureStopsStarted(t *testing.T) {
	var log []string
	r := NewRegistry()
	_ = r.Add(svc{name: "a", log: &log})
	_ = r.Add(svc{name: "b", log: &log, startErr: errors.New("port busy")})
	_ = r.Add(svc{name: "c", log: &log})
	err := r.StartAll(context.Background())
	if err == nil {
		t.Fatal("no error")
	}
	if want := []string{"start a", "start b", "stop a"}; !slices.Equal(log, want) {
		t.Fatalf("log %v", log)
	}
}

func TestStopAllJoinsErrors(t *testing.T) {
	var log []string
	r := NewRegistry()
	e1, e2 := errors.New("e1"), errors.New("e2")
	_ = r.Add(svc{name: "a", log: &log, stopErr: e1})
	_ = r.Add(svc{name: "b", log: &log, stopErr: e2})
	_ = r.StartAll(context.Background())
	err := r.StopAll(context.Background())
	if !errors.Is(err, e1) || !errors.Is(err, e2) {
		t.Fatalf("got %v", err)
	}
	if len(r.Services()) != 2 {
		t.Fatal("services lost")
	}
}

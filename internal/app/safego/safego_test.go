package safego

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestDoRecoversWithoutValue(t *testing.T) {
	Reset()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	err := Do(log, "svc", func() { panic("secret prompt text") })
	var pe *PanicError
	if !errors.As(err, &pe) || pe.Type != "string" || pe.Service != "svc" {
		t.Fatalf("Do = %v", err)
	}
	if !IsPanic(err) {
		t.Fatal("IsPanic")
	}
	if strings.Contains(buf.String(), "secret") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("panic value leaked: %s / %v", buf.String(), err)
	}
	if !strings.Contains(buf.String(), "TestDoRecoversWithoutValue") {
		t.Fatalf("frames missing: %s", buf.String())
	}
	if err := Do(log, "svc", func() {}); err != nil {
		t.Fatal(err)
	}
	st := Stats()
	if len(st) != 1 || st[0].Panics != 1 || st[0].LastType != "string" {
		t.Fatalf("Stats = %+v", st)
	}
}

func TestDoErrRuntimeError(t *testing.T) {
	Reset()
	log := slog.New(slog.DiscardHandler)
	err := DoErr(log, "svc", func() error {
		var s []int
		_ = s[3]
		return nil
	})
	var pe *PanicError
	if !errors.As(err, &pe) || !strings.Contains(pe.Runtime, "index out of range") {
		t.Fatalf("DoErr = %#v", err)
	}
	want := errors.New("plain")
	if err := DoErr(log, "svc", func() error { return want }); err != want {
		t.Fatalf("DoErr passes errors through: %v", err)
	}
}

func TestGo(t *testing.T) {
	Reset()
	done := make(chan struct{})
	Go(slog.New(slog.DiscardHandler), "g", func() {
		defer close(done)
		panic(errors.New("boom"))
	})
	<-done
	// The count lands just after fn's deferred close.
	for range 500 {
		if s := Stats(); len(s) == 1 && s[0].Panics == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Stats = %+v", Stats())
}

package calendar

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// poisonAppender panics for one source's events, like a parser or diff bug
// tripped by one feed would.
type poisonAppender struct {
	*harnessAppender
	poison string
}

func (a poisonAppender) Append(ctx context.Context, drafts []events.Draft) ([]events.Envelope, error) {
	for _, d := range drafts {
		if d.Stream == events.CalendarStream(a.poison) {
			panic("SUMMARY of a secret meeting")
		}
	}
	return a.harnessAppender.Append(ctx, drafts)
}

// TestPollerRecoversPoisonSource (M2): a source whose sync panics gets a
// sync error (with no panic text), and the other sources still sync.
func TestPollerRecoversPoisonSource(t *testing.T) {
	e := newTestEnv(t)
	bad := newICSServer(t, feed(single("a@x", "Alpha", e.now.Add(-time.Hour))))
	good := newICSServer(t, feed(single("b@x", "Beta", e.now.Add(-time.Hour))))
	badID := e.add(model.CalendarICSURL, bad.URL+"/bad.ics")
	goodID := e.add(model.CalendarICSURL, good.URL+"/good.ics")
	e.poller.cfg.Appender = poisonAppender{harnessAppender: e.app, poison: badID}
	e.poller.SyncAll(context.Background())
	if n := len(e.eventsOf(goodID, events.TypeCalendarEventUpserted)); n != 1 {
		t.Fatalf("good source: %d upserts", n)
	}
	srcs, err := NewRepo(e.h.DB).Sources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		if s.ID == badID && (s.LastError == "" || strings.Contains(s.LastError, "secret meeting") || !strings.Contains(s.LastError, "panic")) {
			t.Fatalf("poison source state %+v", s)
		}
		if s.ID == goodID && s.LastError != "" {
			t.Fatalf("good source state %+v", s)
		}
	}
}

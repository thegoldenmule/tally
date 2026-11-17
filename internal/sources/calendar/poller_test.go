package calendar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
	"github.com/thegoldenmule/tally/internal/sources/calendar/projector"
	"github.com/thegoldenmule/tally/internal/store"
)

// harnessAppender appends through the projtest harness so projections update.
type harnessAppender struct {
	mu sync.Mutex
	h  *projtest.Harness
}

func (a *harnessAppender) Append(_ context.Context, drafts []events.Draft) ([]events.Envelope, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.h.Append(drafts...), nil
}

var _ store.Appender = (*harnessAppender)(nil)

type testEnv struct {
	t      *testing.T
	h      *projtest.Harness
	app    *harnessAppender
	secret *SecretStore
	mgr    *Manager
	poller *Poller
	now    time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	keyring.MockInit()
	h := projtest.New(t, projector.New())
	e := &testEnv{t: t, h: h, app: &harnessAppender{h: h}, secret: NewSecretStore(t.TempDir()), now: fixtureNow}
	e.mgr = &Manager{Appender: e.app, Secrets: e.secret}
	e.poller = NewPoller(Config{
		Appender: e.app, Repo: NewRepo(h.DB), SyncState: NewSyncStateStore(h.DB), Secrets: e.secret,
		Emails:   func() []string { return []string{"me@example.com"} },
		Location: func() *time.Location { return time.UTC },
		Now:      func() time.Time { return e.now },
	})
	return e
}

func (e *testEnv) add(kind model.CalendarSourceKind, secret string, approved ...string) string {
	e.t.Helper()
	id, err := e.mgr.Add(context.Background(), SourceSpec{Kind: kind, DisplayName: "Test", Secret: secret, ApprovedHosts: approved})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// eventsOf returns the calendar events of the source, in order, by type.
func (e *testEnv) eventsOf(id string, types ...string) []events.Envelope {
	e.t.Helper()
	all, err := e.h.Store.ReadStream(context.Background(), events.CalendarStream(id), 0)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []events.Envelope
	for _, env := range all {
		for _, ty := range types {
			if env.Type == ty {
				out = append(out, env)
			}
		}
	}
	return out
}

func (e *testEnv) storedKeys(id string) []string {
	e.t.Helper()
	rows, err := e.h.DB.Query(`SELECT occurrence_key FROM calendar_events WHERE source_id = ? ORDER BY start`, id)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			e.t.Fatal(err)
		}
		keys = append(keys, k)
	}
	return keys
}

func feed(evs ...string) string {
	return string(vcal(evs...))
}

func single(uid, title string, start time.Time) string {
	return vevent("UID:"+uid, "SUMMARY:"+title, "DTSTART:"+start.Format("20060102T150405Z"), "DTEND:"+start.Add(time.Hour).Format("20060102T150405Z"))
}

// icsServer serves a mutable feed with ETag support over loopback http.
type icsServer struct {
	*httptest.Server
	mu     sync.Mutex
	body   string
	etag   int
	hits   atomic.Int32
	cond   atomic.Int32 // requests that carried If-None-Match
	status atomic.Int32 // 0 = normal
}

func newICSServer(t *testing.T, body string) *icsServer {
	s := &icsServer{body: body, etag: 1}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		if code := int(s.status.Load()); code != 0 {
			http.Error(w, "nope", code)
			return
		}
		tag := fmt.Sprintf(`"v%d"`, s.etag)
		if r.Header.Get("If-None-Match") != "" {
			s.cond.Add(1)
		}
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Content-Type", "text/calendar")
		_, _ = w.Write([]byte(s.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *icsServer) set(body string) {
	s.mu.Lock()
	s.body = body
	s.etag++
	s.mu.Unlock()
}

func TestPollerEmitsOnlyOnChange(t *testing.T) {
	e := newTestEnv(t)
	now := e.now
	srv := newICSServer(t, feed(single("a@x", "Alpha", now.Add(-48*time.Hour)), single("b@x", "Beta", now.Add(-24*time.Hour))))
	id := e.add(model.CalendarICSURL, srv.URL+"/private/token-XYZ/basic.ics")
	ctx := context.Background()

	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventUpserted)); n != 2 {
		t.Fatalf("first sync emitted %d upserts", n)
	}
	if got := e.storedKeys(id); len(got) != 2 {
		t.Fatalf("projection %v", got)
	}

	// Same content again (a 304): nothing new, and the validator was used.
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventUpserted, events.TypeCalendarEventRemoved)); n != 2 {
		t.Fatalf("unchanged sync emitted events: %d total", n)
	}
	if srv.cond.Load() != 1 {
		t.Fatalf("conditional GET not sent: %d", srv.cond.Load())
	}

	// The window moves, the feed does not change: still no events (hash is stable).
	e.now = now.Add(time.Hour)
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventUpserted, events.TypeCalendarEventRemoved)); n != 2 {
		t.Fatalf("window move emitted events: %d total", n)
	}

	// Edit Beta's title and delete Alpha: one upsert, one removal.
	srv.set(feed(single("b@x", "Beta (renamed)", now.Add(-24*time.Hour))))
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventUpserted)); n != 3 {
		t.Fatalf("upserts %d", n)
	}
	rem := e.eventsOf(id, events.TypeCalendarEventRemoved)
	if len(rem) != 1 || !strings.Contains(string(rem[0].Data), `"a@x"`) {
		t.Fatalf("removals %+v", rem)
	}
	if got := e.storedKeys(id); len(got) != 1 || got[0] != "b@x" {
		t.Fatalf("projection %v", got)
	}

	// Sync state is recorded for Settings → Sources.
	srcs, err := NewRepo(e.h.DB).Sources(ctx)
	if err != nil || len(srcs) != 1 || srcs[0].LastSyncAt == nil || srcs[0].LastError != "" || srcs[0].EventCount != 1 ||
		srcs[0].Host == "" || srcs[0].SecretRef != SecretRef(id) {
		t.Fatalf("sources %+v %v", srcs, err)
	}
	// The URL (a secret) is nowhere in any event.
	all, _ := e.h.Store.ReadAfter(ctx, 0, 1000)
	for _, env := range all {
		if strings.Contains(string(env.Data), "token-XYZ") {
			t.Fatalf("secret leaked into %s: %s", env.Type, env.Data)
		}
	}
}

func TestAgedOutEventsAreNotRemoved(t *testing.T) {
	e := newTestEnv(t)
	now := e.now
	old := single("old@x", "Old meeting", now.Add(-20*24*time.Hour))
	cur := single("cur@x", "Current", now.Add(-time.Hour))
	srv := newICSServer(t, feed(old, cur))
	id := e.add(model.CalendarICSURL, srv.URL+"/c.ics")
	ctx := context.Background()
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(e.storedKeys(id)) != 2 {
		t.Fatalf("keys %v", e.storedKeys(id))
	}

	// Five days later the old meeting is outside the window. The provider has
	// also stopped publishing it. It must keep its last state.
	e.now = now.Add(5 * 24 * time.Hour)
	srv.set(feed(cur))
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventRemoved)); n != 0 {
		t.Fatalf("aged-out event was removed (%d removals)", n)
	}
	if got := e.storedKeys(id); len(got) != 2 {
		t.Fatalf("projection lost the aged-out event: %v", got)
	}

	// An event that is still inside the window and disappears IS removed.
	// (cur is at now-1h, i.e. 5d-1h in the past: still inside the 21-day window.)
	srv.set(feed())
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	rem := e.eventsOf(id, events.TypeCalendarEventRemoved)
	if len(rem) != 1 || !strings.Contains(string(rem[0].Data), "cur@x") {
		t.Fatalf("removals %+v", rem)
	}
	if got := e.storedKeys(id); len(got) != 1 || got[0] != "old@x" {
		t.Fatalf("projection %v", got)
	}
}

func TestMovedOutOfWindowIsUpdateNotRemoval(t *testing.T) {
	w := WindowAt(fixtureNow)
	inside := single("m@x", "Move me", fixtureNow.Add(-time.Hour))
	moved := single("m@x", "Move me", fixtureNow.Add(30*24*time.Hour))
	first, err := Expand([]byte(feed(inside)), ExpandOptions{SourceID: "s", Window: w})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Expand([]byte(feed(moved)), ExpandOptions{SourceID: "s", Window: w})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Occurrences) != 0 || len(second.Outside) != 1 {
		t.Fatalf("%+v", second)
	}
	known := []Known{{Key: "m@x", Start: first.Occurrences[0].Start, Hash: first.Occurrences[0].Hash}}
	up, rem := Diff(w, second, known)
	if len(rem) != 0 || len(up) != 1 || !up[0].Start.Equal(fixtureNow.Add(30*24*time.Hour)) {
		t.Fatalf("upserts %+v removed %v", up, rem)
	}
}

func TestFetchErrorKeepsStateAndHidesURL(t *testing.T) {
	e := newTestEnv(t)
	srv := newICSServer(t, feed(single("a@x", "Alpha", e.now.Add(-time.Hour))))
	secretPath := "/private/very-secret-token/basic.ics"
	id := e.add(model.CalendarICSURL, srv.URL+secretPath)
	ctx := context.Background()
	if err := e.poller.SyncSource(ctx, id); err != nil {
		t.Fatal(err)
	}
	srv.status.Store(500)
	err := e.poller.SyncSource(ctx, id)
	if err == nil || strings.Contains(err.Error(), "very-secret-token") {
		t.Fatalf("error %v", err)
	}
	srv.status.Store(0)
	srv.Close() // connection refused: *url.Error would normally carry the URL
	err = e.poller.SyncSource(ctx, id)
	if err == nil || strings.Contains(err.Error(), "very-secret-token") {
		t.Fatalf("error leaks the URL: %v", err)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarEventRemoved)); n != 0 {
		t.Fatal("a failed fetch must not remove anything")
	}
	srcs, _ := NewRepo(e.h.DB).Sources(ctx)
	if srcs[0].LastError == "" || srcs[0].LastSyncAt == nil || strings.Contains(srcs[0].LastError, "very-secret-token") {
		t.Fatalf("sync state %+v", srcs[0])
	}
}

func TestICSURLFetcherConditionalGet(t *testing.T) {
	srv := newICSServer(t, feed(single("a@x", "Alpha", fixtureNow)))
	client := egress.New(Rules("t", "127.0.0.1", nil, false))
	f := NewICSURLFetcher(client, srv.URL+"/x.ics")
	first, err := f.Fetch(context.Background(), Window{})
	if err != nil || first.NotModified || len(first.Docs) != 1 {
		t.Fatalf("%+v %v", first, err)
	}
	second, err := f.Fetch(context.Background(), Window{})
	if err != nil || !second.NotModified || string(second.Docs[0]) != string(first.Docs[0]) {
		t.Fatalf("304 path: %+v %v", second, err)
	}
	srv.set(feed(single("a@x", "Alpha v2", fixtureNow)))
	third, err := f.Fetch(context.Background(), Window{})
	if err != nil || third.NotModified || !strings.Contains(string(third.Docs[0]), "Alpha v2") {
		t.Fatalf("changed: %+v %v", third, err)
	}
}

func TestICSURLFetcherEgressAllowlist(t *testing.T) {
	secretURL := "http://calendar.example.com/private/secret-token/basic.ics"
	f := NewICSURLFetcher(egress.New(Rules("1", "calendar.example.com", nil, false)), secretURL)
	_, err := f.Fetch(context.Background(), Window{})
	var be *egress.BlockedError
	if !errors.Is(err, egress.ErrBlocked) || !errors.As(err, &be) || be.Reason != egress.ReasonInsecureScheme {
		t.Fatalf("plain http to a remote host: %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaks the URL: %v", err)
	}
	other := NewICSURLFetcher(egress.New(Rules("1", "calendar.example.com", nil, false)), "https://evil.example.net/x.ics")
	_, err = other.Fetch(context.Background(), Window{})
	if !errors.As(err, &be) || be.Reason != egress.ReasonHostNotAllowed || be.Source != "calendar:1" {
		t.Fatalf("other host: %v", err)
	}
}

func TestWebcalSchemeIsHTTPS(t *testing.T) {
	if got := normalizeURL("webcal://p01.example.com/a.ics"); got != "https://p01.example.com/a.ics" {
		t.Fatal(got)
	}
	if hostOf("webcals://cal.example.com:8443/x") != "cal.example.com" {
		t.Fatal("host")
	}
}

func TestPollerWatchesLocalFile(t *testing.T) {
	e := newTestEnv(t)
	path := filepath.Join(t.TempDir(), "me.ics")
	write := func(body string) {
		t.Helper()
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil { // atomic replace, like editors and sync clients
			t.Fatal(err)
		}
	}
	write(feed(single("a@x", "Alpha", e.now.Add(-time.Hour))))
	id := e.add(model.CalendarICSFile, path)
	e.poller.cfg.Interval = func() time.Duration { return time.Hour }
	if err := e.poller.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.poller.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	waitKeys := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			e.app.mu.Lock()
			n := len(e.storedKeys(id))
			e.app.mu.Unlock()
			if n == want {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("projection did not reach %d events", want)
	}
	waitKeys(1) // initial sync
	// The watch is registered after the first sync; give it a moment, then change the file.
	time.Sleep(300 * time.Millisecond)
	write(feed(single("a@x", "Alpha", e.now.Add(-time.Hour)), single("b@x", "Beta", e.now.Add(-2*time.Hour))))
	waitKeys(2)
}

func TestPollerLifecycle(t *testing.T) {
	e := newTestEnv(t)
	if e.poller.Name() != "calendar-poller" {
		t.Fatal(e.poller.Name())
	}
	ctx := context.Background()
	if err := e.poller.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.poller.Start(ctx); err == nil {
		t.Fatal("second Start must fail")
	}
	e.poller.Refresh()
	if err := e.poller.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.poller.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestManagerAddUpdateRemove(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if _, err := e.mgr.Add(ctx, SourceSpec{Kind: model.CalendarICSURL, DisplayName: "x", Secret: "not a url"}); err == nil {
		t.Fatal("invalid URL accepted")
	}
	id := e.add(model.CalendarICSURL, "https://calendar.google.com/calendar/ical/secret/basic.ics", "lh3.example.com")
	srcs, _ := NewRepo(e.h.DB).Sources(ctx)
	if len(srcs) != 1 || srcs[0].Host != "calendar.google.com" || len(srcs[0].ApprovedHosts) != 1 || srcs[0].Kind != model.CalendarICSURL {
		t.Fatalf("%+v", srcs)
	}
	if v, err := e.secret.Get(srcs[0].SecretRef); err != nil || !strings.Contains(v, "secret") {
		t.Fatalf("secret %q %v", v, err)
	}
	if err := e.mgr.Update(ctx, srcs[0], SourceSpec{Kind: model.CalendarICSURL, DisplayName: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	srcs, _ = NewRepo(e.h.DB).Sources(ctx)
	if srcs[0].DisplayName != "Renamed" || srcs[0].Host != "calendar.google.com" || len(srcs[0].ApprovedHosts) != 0 {
		t.Fatalf("update replaces the whole configuration: %+v", srcs[0])
	}
	if err := e.mgr.Remove(ctx, srcs[0]); err != nil {
		t.Fatal(err)
	}
	if srcs, _ = NewRepo(e.h.DB).Sources(ctx); len(srcs) != 0 {
		t.Fatalf("%+v", srcs)
	}
	if _, err := e.secret.Get(SecretRef(id)); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("secret not deleted: %v", err)
	}
}

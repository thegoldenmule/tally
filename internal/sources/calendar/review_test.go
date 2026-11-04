package calendar

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

func TestSubDailyRulesExpand(t *testing.T) {
	data := vcal(vevent("UID:h@x", "DTSTART:20261101T000000Z", "DTEND:20261101T003000Z", "RRULE:FREQ=HOURLY;INTERVAL=12", "SUMMARY:Pump"))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 3, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 1, 0, 0), utc(2026, 11, 1, 12, 0), utc(2026, 11, 2, 0, 0), utc(2026, 11, 2, 12, 0))

	mins := vcal(vevent("UID:m@x", "DTSTART:20261102T100000Z", "DTEND:20261102T100100Z", "RRULE:FREQ=MINUTELY;INTERVAL=30;COUNT=4", "SUMMARY:Tick"))
	res = expand(t, mins, utc(2026, 11, 2, 0, 0), utc(2026, 11, 3, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 2, 10, 0), utc(2026, 11, 2, 10, 30), utc(2026, 11, 2, 11, 0), utc(2026, 11, 2, 11, 30))
}

func TestPathologicalRuleIsBounded(t *testing.T) {
	data := vcal(vevent("UID:s@x", "DTSTART:20200101T000000Z", "DTEND:20200101T000001Z", "RRULE:FREQ=SECONDLY", "SUMMARY:Spin"))
	done := make(chan Result, 1)
	go func() { done <- expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 3, 0, 0), time.UTC) }()
	select {
	case res := <-done:
		if len(res.Occurrences) > maxExpand {
			t.Fatalf("%d occurrences", len(res.Occurrences))
		}
	case <-time.After(20 * time.Second):
		t.Fatal("expansion of a SECONDLY rule did not stop")
	}
}

func TestFileErrorsDoNotLeakThePath(t *testing.T) {
	_, err := FileFetcher{Path: filepath.Join(t.TempDir(), "very-secret-dir", "me.ics")}.Fetch(context.Background(), Window{})
	if err == nil || strings.Contains(err.Error(), "very-secret-dir") {
		t.Fatalf("error %v", err)
	}
}

func TestSamePathCaseRules(t *testing.T) {
	if !samePath("/a/b/../c/Me.ics", "/a/c/Me.ics") {
		t.Fatal("clean paths differ")
	}
	want := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if got := samePath("/a/c/Me.ICS", "/a/c/me.ics"); got != want {
		t.Fatalf("case-insensitive compare = %v on %s", got, runtime.GOOS)
	}
}

func TestSharedDirectoryWatchSurvivesSiblingRemoval(t *testing.T) {
	e := newTestEnv(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pa := write("a.ics", feed(single("a@x", "A", e.now.Add(-time.Hour))))
	pb := write("b.ics", feed(single("b@x", "B", e.now.Add(-time.Hour))))
	idA := e.add(model.CalendarICSFile, pa)
	idB := e.add(model.CalendarICSFile, pb)
	e.poller.cfg.Interval = func() time.Duration { return time.Hour }
	if err := e.poller.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.poller.Stop(ctx)
	})
	waitKeys := func(id string, want int) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			e.app.mu.Lock()
			n := len(e.storedKeys(id))
			e.app.mu.Unlock()
			if n == want {
				return
			}
		}
		t.Fatalf("source %s did not reach %d events", id, want)
	}
	waitKeys(idA, 1)
	waitKeys(idB, 1)
	// Remove A: the shared directory must stay watched for B.
	srcs, _ := NewRepo(e.h.DB).Sources(context.Background())
	for _, s := range srcs {
		if s.ID == idA {
			if err := e.mgr.Remove(context.Background(), s); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.poller.Refresh()
	time.Sleep(500 * time.Millisecond)
	write("b.ics", feed(single("b@x", "B", e.now.Add(-time.Hour)), single("b2@x", "B2", e.now.Add(-2*time.Hour))))
	waitKeys(idB, 2)
}

func TestStalledSourceDoesNotBlockOthers(t *testing.T) {
	e := newTestEnv(t)
	e.poller.cfg.SyncTimeout = 400 * time.Millisecond
	release := make(chan struct{})
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/calendar")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select { // headers sent, body never finishes
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(stall.Close)
	t.Cleanup(func() { close(release) })
	ok := newICSServer(t, feed(single("a@x", "A", e.now.Add(-time.Hour))))
	idStall := e.add(model.CalendarICSURL, stall.URL+"/s.ics")
	idOK := e.add(model.CalendarICSURL, ok.URL+"/ok.ics")

	done := make(chan struct{})
	go func() { e.poller.SyncAll(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("SyncAll blocked on a stalled host")
	}
	if len(e.storedKeys(idOK)) != 1 {
		t.Fatal("healthy source not synced")
	}
	srcs, _ := NewRepo(e.h.DB).Sources(context.Background())
	for _, s := range srcs {
		if s.ID == idStall && s.LastError == "" {
			t.Fatal("stalled source reports no error")
		}
	}
}

func TestRemovedSourcesLoseTheirFetchers(t *testing.T) {
	e := newTestEnv(t)
	srv := newICSServer(t, feed(single("a@x", "A", e.now.Add(-time.Hour))))
	id := e.add(model.CalendarICSURL, srv.URL+"/c.ics")
	e.poller.SyncAll(context.Background())
	if _, ok := e.poller.fetchers[id]; !ok {
		t.Fatal("no fetcher cached")
	}
	srcs, _ := NewRepo(e.h.DB).Sources(context.Background())
	if err := e.mgr.Remove(context.Background(), srcs[0]); err != nil {
		t.Fatal(err)
	}
	e.poller.SyncAll(context.Background())
	if len(e.poller.fetchers) != 0 {
		t.Fatalf("fetchers left: %d", len(e.poller.fetchers))
	}
}

func TestCalDAVChangeTagUsesDiscoveredEndpoint(t *testing.T) {
	real := newFakeCalDAV(t, string(vcal(single("a@x", "A", fixtureNow.Add(-time.Hour)))))
	// The configured host only redirects /.well-known/caldav to another host.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/caldav" {
			http.Redirect(w, r, real.URL+"/dav/", http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(front.Close)
	cfg := CalDAVSecret{URL: front.URL, Username: "alex", Password: "app-password-123"}
	f := NewCalDAVFetcher(newClient("cd", "127.0.0.1"), cfg, func() time.Time { return fixtureNow })
	w := WindowAt(fixtureNow)
	if _, err := f.Fetch(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	second, err := f.Fetch(context.Background(), w)
	if err != nil || !second.NotModified || real.reports.Load() != 1 || real.ctags.Load() < 2 {
		t.Fatalf("notModified %v err %v reports %d ctag requests %d", second.NotModified, err, real.reports.Load(), real.ctags.Load())
	}
}

func newClient(source, host string) *http.Client { return egress.New(Rules(source, host, nil, false)) }

package calendar

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// fakeCalDAV is a minimal CalDAV server: /.well-known/caldav redirect, principal,
// calendar home, two calendars (one events, one tasks), ctag, calendar-query.
type fakeCalDAV struct {
	*httptest.Server
	ctag    atomic.Int32
	reports atomic.Int32
	ctags   atomic.Int32
	query   atomic.Value // last REPORT body
	objects []string     // ICS documents of the events calendar
}

const msHead = `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/">`

func ok(inner string) string {
	return `<D:propstat><D:prop>` + inner + `</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>`
}

func respond(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = io.WriteString(w, msHead+body+`</D:multistatus>`)
}

func newFakeCalDAV(t *testing.T, objects ...string) *fakeCalDAV {
	f := &fakeCalDAV{objects: objects}
	f.ctag.Store(1)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, okAuth := r.BasicAuth(); !okAuth || u != "alex" || p != "app-password-123" {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/.well-known/caldav" { // the client trims trailing slashes
			r.URL.Path = strings.TrimSuffix(r.URL.Path, "/") + "/"
		}
		switch {
		case r.URL.Path == "/.well-known/caldav":
			http.Redirect(w, r, "/dav/", http.StatusMovedPermanently)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/":
			respond(w, `<D:response><D:href>/dav/</D:href>`+ok(`<D:current-user-principal><D:href>/dav/principals/alex/</D:href></D:current-user-principal>`)+`</D:response>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/principals/alex/":
			respond(w, `<D:response><D:href>/dav/principals/alex/</D:href>`+ok(`<C:calendar-home-set><D:href>/dav/calendars/alex/</D:href></C:calendar-home-set>`)+`</D:response>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/calendars/alex/":
			respond(w,
				`<D:response><D:href>/dav/calendars/alex/</D:href>`+ok(`<D:resourcetype><D:collection/></D:resourcetype>`)+`</D:response>`+
					`<D:response><D:href>/dav/calendars/alex/work/</D:href>`+ok(
					`<D:resourcetype><D:collection/><C:calendar/></D:resourcetype><D:displayname>Work</D:displayname>`+
						`<C:supported-calendar-component-set><C:comp name="VEVENT"/></C:supported-calendar-component-set>`)+`</D:response>`+
					`<D:response><D:href>/dav/calendars/alex/tasks/</D:href>`+ok(
					`<D:resourcetype><D:collection/><C:calendar/></D:resourcetype><D:displayname>Tasks</D:displayname>`+
						`<C:supported-calendar-component-set><C:comp name="VTODO"/></C:supported-calendar-component-set>`)+`</D:response>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/calendars/alex/work/":
			f.ctags.Add(1)
			if !strings.Contains(string(body), "getctag") {
				http.Error(w, "unexpected propfind", http.StatusBadRequest)
				return
			}
			respond(w, `<D:response><D:href>/dav/calendars/alex/work/</D:href>`+ok(fmt.Sprintf(`<CS:getctag>ctag-%d</CS:getctag>`, f.ctag.Load()))+`</D:response>`)
		case r.Method == "REPORT" && r.URL.Path == "/dav/calendars/alex/work/":
			f.reports.Add(1)
			f.query.Store(string(body))
			var rs strings.Builder
			for i, o := range f.objects {
				rs.WriteString(fmt.Sprintf(`<D:response><D:href>/dav/calendars/alex/work/obj%d.ics</D:href>`, i) +
					ok(fmt.Sprintf(`<D:getetag>"e%d"</D:getetag><C:calendar-data>%s</C:calendar-data>`, i, xmlEscape(o))) + `</D:response>`)
			}
			respond(w, rs.String())
		default:
			http.Error(w, "not found: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func calDAVFetcher(srv *fakeCalDAV, user, pass string, now func() time.Time) *CalDAVFetcher {
	cfg := CalDAVSecret{URL: srv.URL, Username: user, Password: pass}
	return NewCalDAVFetcher(egress.New(Rules("cd", "127.0.0.1", nil, false)), cfg, now)
}

func TestCalDAVDiscoveryQueryAndChangeTag(t *testing.T) {
	a := string(vcal(single("a@x", "Alpha", fixtureNow.Add(-time.Hour))))
	b := string(vcal(single("b@x", "Beta", fixtureNow.Add(-2*time.Hour))))
	srv := newFakeCalDAV(t, a, b)
	clock := fixtureNow
	f := calDAVFetcher(srv, "alex", "app-password-123", func() time.Time { return clock })
	w := WindowAt(fixtureNow)

	feed1, err := f.Fetch(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	if feed1.NotModified || len(feed1.Docs) != 2 {
		t.Fatalf("first fetch: %d docs, notModified %v", len(feed1.Docs), feed1.NotModified)
	}
	q, _ := srv.query.Load().(string)
	if !strings.Contains(q, "time-range") || !strings.Contains(q, w.From.UTC().Format("20060102T150405Z")) || !strings.Contains(q, w.To.UTC().Format("20060102T150405Z")) {
		t.Fatalf("calendar-query has no window: %s", q)
	}
	var occ []model.CalendarOccurrence
	for _, d := range feed1.Docs {
		res, err := Expand(d, ExpandOptions{SourceID: "s", Window: w})
		if err != nil {
			t.Fatal(err)
		}
		occ = append(occ, res.Occurrences...)
	}
	if len(occ) != 2 {
		t.Fatalf("expanded %d occurrences", len(occ))
	}

	// Unchanged ctag: no REPORT, cached documents are reused.
	feed2, err := f.Fetch(context.Background(), w)
	if err != nil || !feed2.NotModified || len(feed2.Docs) != 2 || srv.reports.Load() != 1 {
		t.Fatalf("ctag unchanged: %+v err %v reports %d", feed2.NotModified, err, srv.reports.Load())
	}
	// Changed ctag: queried again.
	srv.ctag.Add(1)
	if feed3, err := f.Fetch(context.Background(), w); err != nil || feed3.NotModified || srv.reports.Load() != 2 {
		t.Fatalf("ctag changed: %v reports %d", err, srv.reports.Load())
	}
	// A stale cache is refetched even with the same ctag (recurrences enter the window over time).
	clock = clock.Add(calDAVCacheTTL + time.Minute)
	if _, err := f.Fetch(context.Background(), w); err != nil || srv.reports.Load() != 3 {
		t.Fatalf("expired cache: %v reports %d", err, srv.reports.Load())
	}
}

func TestCalDAVBadCredentialsDoNotLeak(t *testing.T) {
	srv := newFakeCalDAV(t)
	f := calDAVFetcher(srv, "alex", "wrong-password", time.Now)
	_, err := f.Fetch(context.Background(), WindowAt(fixtureNow))
	if err == nil || strings.Contains(err.Error(), "wrong-password") {
		t.Fatalf("error %v", err)
	}
}

func TestCalDAVThroughPoller(t *testing.T) {
	e := newTestEnv(t)
	srv := newFakeCalDAV(t, string(vcal(single("a@x", "Alpha", e.now.Add(-time.Hour)))))
	id := e.add(model.CalendarCalDAV, CalDAVSecret{URL: srv.URL, Username: "alex", Password: "app-password-123"}.Encode())
	if err := e.poller.SyncSource(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.storedKeys(id); len(got) != 1 || got[0] != "a@x" {
		t.Fatalf("%v", got)
	}
	if n := len(e.eventsOf(id, events.TypeCalendarSourceAdded)); n != 1 {
		t.Fatal(n)
	}
	for _, env := range e.eventsOf(id, events.TypeCalendarSourceAdded) {
		if strings.Contains(string(env.Data), "app-password-123") {
			t.Fatalf("password leaked: %s", env.Data)
		}
	}
	srcs, _ := NewRepo(e.h.DB).Sources(context.Background())
	if srcs[0].Host != "127.0.0.1" {
		t.Fatalf("host %q", srcs[0].Host)
	}
}

func TestSerializeComponentKeepsExpansionIdentical(t *testing.T) {
	for _, name := range []string{"google.ics", "outlook.ics"} {
		raw := readFixture(t, name)
		cal, err := ical.NewDecoder(bytes.NewReader(raw)).Decode()
		if err != nil {
			t.Fatal(err)
		}
		w := WindowAt(fixtureNow)
		opt := ExpandOptions{SourceID: "s", Emails: []string{"alex@example.com"}, Location: time.UTC, Window: w}
		want, err := Expand(raw, opt)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Expand(serializeComponent(cal.Component), opt)
		if err != nil {
			t.Fatal(err)
		}
		if len(want.Occurrences) == 0 || len(got.Occurrences) != len(want.Occurrences) {
			t.Fatalf("%s: %d vs %d occurrences", name, len(got.Occurrences), len(want.Occurrences))
		}
		for i := range want.Occurrences {
			if got.Occurrences[i] != want.Occurrences[i] {
				t.Errorf("%s: occurrence %d differs:\n got %+v\nwant %+v", name, i, got.Occurrences[i], want.Occurrences[i])
			}
		}
	}
}

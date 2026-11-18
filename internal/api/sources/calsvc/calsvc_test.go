package calsvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/sources"
	"github.com/thegoldenmule/tally/internal/api/sources/calsvc"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
	"github.com/thegoldenmule/tally/internal/store"
)

var ctx = context.Background()

// now is inside google.ics's weekly standup range.
var now = time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC)

type fakePoller struct {
	mu        sync.Mutex
	synced    []string
	refreshes int
	sync      func(id string) error
}

func (p *fakePoller) SyncSource(_ context.Context, id string) error {
	p.mu.Lock()
	p.synced = append(p.synced, id)
	p.mu.Unlock()
	if p.sync != nil {
		return p.sync(id)
	}
	return nil
}

func (p *fakePoller) Refresh() {
	p.mu.Lock()
	p.refreshes++
	p.mu.Unlock()
}

type env struct {
	t      *testing.T
	mux    *http.ServeMux
	store  *store.DB
	poller *fakePoller
}

func setup(t *testing.T) *env {
	t.Helper()
	keyring.MockInit() // never the real OS keychain
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	d, err := store.Open(ctx, filepath.Join(dataDir, "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	p := &fakePoller{}
	svc := &calsvc.Service{
		Manager: &calendar.Manager{Appender: d, Secrets: calendar.NewSecretStore(dataDir)},
		Repo:    calendar.NewRepo(d.ReadDB()), Poller: p, Now: func() time.Time { return now },
		Emails: func() []string { return []string{"alex@example.com"} }, Location: func() *time.Location { return time.UTC },
	}
	mux := http.NewServeMux()
	api.New(mux, api.Deps{Sources: sources.Deps{Calendars: svc, Read: d.ReadDB(), Appender: d, Now: func() time.Time { return now }}})
	return &env{t: t, mux: mux, store: d, poller: p}
}

func (e *env) do(method, path string, body any, out any) int {
	e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	return rec.Code
}

func ics(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "sources", "calendar", "testdata", "google.ics"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// hostCounter counts requests per Host name, so a test can assert that a
// host was never contacted.
type hostCounter struct {
	mu sync.Mutex
	n  map[string]int
}

func (c *hostCounter) add(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	host, _, _ := strings.Cut(r.Host, ":")
	c.n[strings.ToLower(host)]++
}

func (c *hostCounter) get(host string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[host]
}

// icsServer serves the ICS at /cal.ics on 127.0.0.1; /moved.ics redirects
// to the same server under the name "localhost" (another host for egress).
// hits counts requests by Host.
func icsServer(t *testing.T, hits *hostCounter) *httptest.Server {
	t.Helper()
	body := ics(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.add(r)
		}
		switch r.URL.Path {
		case "/cal.ics":
			w.Header().Set("Content-Type", "text/calendar")
			_, _ = w.Write(body)
		case "/moved.ics":
			port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
			http.Redirect(w, r, "http://localhost:"+port+"/cal.ics", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTestCalendarAndRedirectApproval(t *testing.T) {
	e := setup(t)
	hits := &hostCounter{}
	srv := icsServer(t, hits)

	var res sources.CalendarTestResult
	if code := e.do("POST", "/api/calendars/test", map[string]any{"kind": "ics_url", "display_name": "Work", "url": srv.URL + "/cal.ics"}, &res); code != 200 {
		t.Fatalf("test: %d", code)
	}
	if !res.OK || res.Occurrences == 0 || len(res.HostsNeedingApproval) != 0 || res.Error != "" {
		t.Fatalf("test result %+v", res)
	}

	// A redirect to another host is refused before it is followed: the
	// unapproved host receives no request at all (the secret URL could leak
	// in the path or Referer), and only that first hop is reported.
	res = sources.CalendarTestResult{}
	e.do("POST", "/api/calendars/test", map[string]any{"kind": "ics_url", "display_name": "Work", "url": srv.URL + "/moved.ics"}, &res)
	if res.OK || len(res.HostsNeedingApproval) != 1 || res.HostsNeedingApproval[0] != "localhost" || strings.Contains(res.Error, "/moved.ics") {
		t.Fatalf("redirect result %+v", res)
	}
	if n := hits.get("localhost"); n != 0 {
		t.Fatalf("the unapproved host got %d requests", n)
	}
	// Once approved, the same test passes.
	res = sources.CalendarTestResult{}
	e.do("POST", "/api/calendars/test", map[string]any{"kind": "ics_url", "display_name": "Work", "url": srv.URL + "/moved.ics",
		"approved_hosts": []string{"LocalHost"}}, &res)
	if !res.OK || res.Occurrences == 0 {
		t.Fatalf("approved redirect result %+v", res)
	}

	// Errors never carry the secret URL.
	res = sources.CalendarTestResult{}
	e.do("POST", "/api/calendars/test", map[string]any{"kind": "ics_url", "display_name": "Work", "url": srv.URL + "/secret-token-404.ics"}, &res)
	if res.OK || res.Error == "" || strings.Contains(res.Error, "secret-token") {
		t.Fatalf("404 result %+v", res)
	}
}

// CalDAV discovery that redirects to an unapproved host: the host is
// reported and receives no request (so never the Basic credentials).
func TestCalDAVRedirectNeverContactsUnapprovedHost(t *testing.T) {
	e := setup(t)
	hits := &hostCounter{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.add(r)
		if r.URL.Path == "/.well-known/caldav" {
			port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
			http.Redirect(w, r, "http://localhost:"+port+"/dav/", http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	var res sources.CalendarTestResult
	code := e.do("POST", "/api/calendars/test", map[string]any{"kind": "caldav", "display_name": "Home", "url": srv.URL,
		"username": "me", "password": "app-pass"}, &res)
	if code != 200 || res.OK || len(res.HostsNeedingApproval) != 1 || res.HostsNeedingApproval[0] != "localhost" {
		t.Fatalf("caldav redirect: %d %+v", code, res)
	}
	if n := hits.get("localhost"); n != 0 {
		t.Fatalf("the unapproved host got %d requests", n)
	}
	if hits.get("127.0.0.1") == 0 {
		t.Fatal("the source host was never asked")
	}
}

func TestCalendarLifecycle(t *testing.T) {
	e := setup(t)
	srv := icsServer(t, nil)
	secretURL := srv.URL + "/cal.ics?token=s3cret"

	var src model.CalendarSource
	if code := e.do("POST", "/api/calendars", map[string]any{"kind": "ics_url", "display_name": " Work ", "url": secretURL,
		"approved_hosts": []string{"localhost"}}, &src); code != 201 {
		t.Fatalf("add: %d %+v", code, src)
	}
	if src.ID == "" || src.DisplayName != "Work" || src.Host != "127.0.0.1" || len(src.ApprovedHosts) != 1 || e.poller.refreshes != 1 {
		t.Fatalf("added %+v (refreshes %d)", src, e.poller.refreshes)
	}
	// The secret is in the keyring only: not in events, not in the list.
	var leaked int
	_ = e.store.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE data LIKE '%s3cret%'`).Scan(&leaked)
	var list []model.CalendarSource
	e.do("GET", "/api/calendars", nil, &list)
	js, _ := json.Marshal(list)
	if leaked != 0 || len(list) != 1 || bytes.Contains(js, []byte("s3cret")) {
		t.Fatalf("leak: %d events, list %s", leaked, js)
	}
	got, err := calendar.NewSecretStore(t.TempDir()).Get(calendar.SecretRef(src.ID))
	if err != nil || got != secretURL {
		t.Fatalf("keyring holds %q %v", got, err)
	}

	// Rename and replace the approved hosts.
	if code := e.do("PATCH", "/api/calendars/"+src.ID, map[string]any{"display_name": "Work cal", "approved_hosts": []string{}}, &src); code != 200 ||
		src.DisplayName != "Work cal" || len(src.ApprovedHosts) != 0 {
		t.Fatalf("patch: %d %+v", code, src)
	}
	if code := e.do("PATCH", "/api/calendars/"+src.ID, map[string]any{"approved_hosts": []string{"bad/host"}}, nil); code != 422 {
		t.Fatalf("bad host: %d", code)
	}
	if code := e.do("POST", "/api/calendars/"+src.ID+"/sync", nil, &src); code != 202 || len(e.poller.synced) != 1 {
		t.Fatalf("sync: %d %v", code, e.poller.synced)
	}
	if code := e.do("POST", "/api/calendars/nope/sync", nil, nil); code != 404 {
		t.Fatalf("sync unknown: %d", code)
	}
	if code := e.do("DELETE", "/api/calendars/"+src.ID, nil, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	list = nil
	e.do("GET", "/api/calendars", nil, &list)
	if len(list) != 0 {
		t.Fatalf("after delete %+v", list)
	}
	if _, err := calendar.NewSecretStore(t.TempDir()).Get(calendar.SecretRef(src.ID)); err == nil {
		t.Fatal("secret not deleted")
	}
	if code := e.do("DELETE", "/api/calendars/"+src.ID, nil, nil); code != 404 {
		t.Fatalf("delete again: %d", code)
	}
}

func TestAddValidation(t *testing.T) {
	e := setup(t)
	for _, body := range []map[string]any{
		{"kind": "ics_url", "display_name": "x", "url": "ftp://example.com/c.ics"},
		{"kind": "ics_url", "display_name": "x"},
		{"kind": "ics_file", "display_name": "x"},
		{"kind": "caldav", "display_name": "x", "url": "https://caldav.example.com"},
		{"kind": "ics_url", "display_name": "   ", "url": "https://example.com/c.ics"},
		{"kind": "ics_url", "display_name": "x", "url": "https://example.com/c.ics", "approved_hosts": []string{"a b"}},
	} {
		if code := e.do("POST", "/api/calendars", body, nil); code != 422 {
			t.Errorf("%v: %d, want 422", body, code)
		}
	}
	// CalDAV credentials are encoded into one keyring secret.
	var src model.CalendarSource
	if code := e.do("POST", "/api/calendars", map[string]any{"kind": "caldav", "display_name": "iCloud", "url": "https://caldav.icloud.com",
		"username": "me@icloud.com", "password": "app-pass"}, &src); code != 201 || src.Host != "caldav.icloud.com" {
		t.Fatalf("caldav: %d %+v", code, src)
	}
	// An ics_file source has no host.
	var file model.CalendarSource
	if code := e.do("POST", "/api/calendars", map[string]any{"kind": "ics_file", "display_name": "File", "path": "/tmp/x.ics"}, &file); code != 201 || file.Host != "" {
		t.Fatalf("file: %d %+v", code, file)
	}
}

func TestRepos(t *testing.T) {
	e := setup(t)
	root := "/src/acme-api"
	id := model.RepoIDForRoot(root)
	d, err := events.NewDraft(events.RepoStream(id), events.RepoDiscoveredV1{Root: root, Name: "acme-api", UserEmail: "me@x.com"},
		events.Meta{Source: events.SourceHook, OccurredAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Append(ctx, []events.Draft{d}); err != nil {
		t.Fatal(err)
	}
	var list []model.Repo
	if code := e.do("GET", "/api/repos", nil, &list); code != 200 || len(list) != 1 || list[0].ID != id || list[0].Ignored {
		t.Fatalf("list: %d %+v", code, list)
	}
	var r model.Repo
	if code := e.do("PATCH", "/api/repos/"+id, map[string]any{"ignored": true}, &r); code != 200 || !r.Ignored {
		t.Fatalf("ignore: %d %+v", code, r)
	}
	// Same value again: no new event.
	e.do("PATCH", "/api/repos/"+id, map[string]any{"ignored": true}, &r)
	var n int
	_ = e.store.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE type = ?`, events.TypeRepoUpdated).Scan(&n)
	if n != 1 {
		t.Fatalf("%d repo.updated events", n)
	}
	if code := e.do("PATCH", "/api/repos/"+id, map[string]any{"ignored": false}, &r); code != 200 || r.Ignored {
		t.Fatalf("unignore: %d %+v", code, r)
	}
	if code := e.do("PATCH", "/api/repos/nope", map[string]any{"ignored": true}, nil); code != 404 {
		t.Fatalf("unknown repo: %d", code)
	}
}

func TestListedRepoFollowsCurrentLink(t *testing.T) {
	e := setup(t)
	add := func(id string, payload any) {
		t.Helper()
		d, err := events.NewDraft(events.RepoStream(id), payload, events.Meta{Source: events.SourceGit, OccurredAt: now})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.Append(ctx, []events.Draft{d}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		var list []sources.ListedRepo
		if code := e.do("GET", "/api/repos", nil, &list); code != 200 {
			t.Fatal(code)
		}
		for _, r := range list {
			if r.ID == "wt" && r.MainRepoID == want {
				return
			}
		}
		t.Fatalf("checkout parent %q missing from %+v", want, list)
	}
	add("main", events.RepoDiscoveredV1{Root: "/repo", Name: "repo"})
	add("wt", events.RepoDiscoveredV1{Root: "/feature", Name: "feature"})
	add("wt", events.RepoWorktreeLinkedV1{MainRepoID: "main", WorktreeRepoID: "wt", CheckoutRoot: "/feature", At: now})
	check("main")
	add("wt", events.RepoWorktreeUnlinkedV1{WorktreeRepoID: "wt", At: now.Add(time.Minute)})
	check("")
}

func TestUnwiredReturns501(t *testing.T) {
	mux := http.NewServeMux()
	api.New(mux, api.Deps{})
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/calendars", ""}, {"GET", "/api/repos", ""},
		{"POST", "/api/calendars/test", `{"kind":"ics_url","display_name":"x","url":"https://e.com/c.ics"}`},
		{"PATCH", "/api/repos/x", `{"ignored":true}`},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if c.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s = %d", c.method, c.path, rec.Code)
		}
	}
}

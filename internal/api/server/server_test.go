package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/model"
)

const (
	testToken  = "4f9c2a1b7d3e8f60a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2"
	otherToken = "0000000000000000000000000000000000000000000000000000000000000001"
	port       = 47999
)

var host = "127.0.0.1:" + strconv.Itoa(port)

type clock struct{ t atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(0, c.t.Load()) }
func (c *clock) add(d time.Duration) { c.t.Add(int64(d)) }

func newServer(t *testing.T, mod func(*Config)) (*Server, *clock) {
	t.Helper()
	clk := &clock{}
	clk.t.Store(time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC).UnixNano())
	cfg := Config{Port: port, Token: testToken, Version: "v-test", Now: clk.now,
		UI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "<html>the app</html>") })}
	if mod != nil {
		mod(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, clk
}

type req struct {
	method, path, host, body string
	header                   map[string]string
	cookies                  []*http.Cookie
}

func do(s *Server, r req) *httptest.ResponseRecorder {
	if r.method == "" {
		r.method = "GET"
	}
	hr := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
	hr.Host = host
	if r.host != "" {
		hr.Host = r.host
	}
	if r.host == "-" {
		hr.Host = ""
	}
	for k, v := range r.header {
		hr.Header.Set(k, v)
	}
	for _, c := range r.cookies {
		hr.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, hr)
	return rec
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func assertSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	h := rec.Header()
	if h.Get("Content-Security-Policy") != ContentSecurityPolicy || !strings.Contains(ContentSecurityPolicy, "default-src 'self'") {
		t.Errorf("CSP %q", h.Get("Content-Security-Policy"))
	}
	if h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers %v", h)
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Errorf("CORS header %s sent", k)
		}
	}
}

func TestHostAllowlist(t *testing.T) {
	s, _ := newServer(t, nil)
	for _, h := range []string{"evil.example", "evil.example:47999", "127.0.0.1:1234", "localhost:5173", "[::1]:47999", "0.0.0.0:47999", "-"} {
		rec := do(s, req{path: "/api/settings", host: h, header: bearer(testToken)})
		if rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("Host %q: %d", h, rec.Code)
		}
		assertSecurityHeaders(t, rec)
	}
	if rec := do(s, req{path: "/api/settings", header: bearer(testToken)}); rec.Code != http.StatusNotImplemented {
		t.Errorf("canonical host: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s, req{path: "/api/settings", host: "127.0.0.1:47999", header: bearer(testToken)}); rec.Code == http.StatusMisdirectedRequest {
		t.Error("canonical host rejected")
	}
	// Dev mode also accepts the Vite origin's host.
	dev, _ := newServer(t, func(c *Config) { c.Dev = true; c.VitePort = 5199 })
	if rec := do(dev, req{path: "/api/settings", host: "localhost:5199", header: bearer(testToken)}); rec.Code != http.StatusNotImplemented {
		t.Errorf("dev Vite host: %d", rec.Code)
	}
	if rec := do(dev, req{path: "/api/settings", host: "localhost:5173", header: bearer(testToken)}); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("dev, other Vite port: %d", rec.Code)
	}
}

func TestLocalhostRedirect(t *testing.T) {
	s, _ := newServer(t, nil)
	rec := do(s, req{path: "/auth?code=abc", host: "LOCALHOST:47999"})
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "http://"+host+"/auth?code=abc" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
	}
	assertSecurityHeaders(t, rec)
}

func TestCrossOriginProtection(t *testing.T) {
	s, _ := newServer(t, nil)
	post := func(srv *Server, h map[string]string) int {
		hdr := bearer(testToken)
		for k, v := range h {
			hdr[k] = v
		}
		hdr["Content-Type"] = "application/json"
		return do(srv, req{method: "POST", path: "/api/undo", body: `{"correlation_id":"x"}`, header: hdr}).Code
	}
	if c := post(s, map[string]string{"Origin": "http://evil.example"}); c != http.StatusForbidden {
		t.Errorf("cross-origin Origin: %d", c)
	}
	if c := post(s, map[string]string{"Sec-Fetch-Site": "cross-site"}); c != http.StatusForbidden {
		t.Errorf("Sec-Fetch-Site cross-site: %d", c)
	}
	if c := post(s, map[string]string{"Origin": "http://localhost:5173"}); c != http.StatusForbidden {
		t.Errorf("Vite origin outside dev mode: %d", c)
	}
	for _, h := range []map[string]string{{"Origin": "http://" + host}, {"Sec-Fetch-Site": "same-origin"}, {}} {
		if c := post(s, h); c == http.StatusForbidden {
			t.Errorf("same-origin or CLI request refused: %v", h)
		}
	}
	dev, _ := newServer(t, func(c *Config) { c.Dev = true })
	if c := post(dev, map[string]string{"Origin": "http://localhost:5173"}); c == http.StatusForbidden {
		t.Error("dev trusted Vite origin refused")
	}
	// Safe methods pass; there is still no CORS.
	rec := do(s, req{method: "OPTIONS", path: "/api/settings", header: map[string]string{
		"Origin": "http://evil.example", "Access-Control-Request-Method": "PUT", "Access-Control-Request-Private-Network": "true"}})
	assertSecurityHeaders(t, rec)
}

func TestBearerToken(t *testing.T) {
	s, _ := newServer(t, nil)
	rec := do(s, req{path: "/api/settings"})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("Content-Type"), "json") || !strings.Contains(rec.Body.String(), "tally open") {
		t.Fatalf("no auth: %d %s %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	assertSecurityHeaders(t, rec)
	for _, h := range []map[string]string{bearer(otherToken), bearer(testToken[:63]), {"Authorization": "Basic " + testToken}, {"Authorization": testToken}} {
		if rec := do(s, req{path: "/api/settings", header: h}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%v: %d", h, rec.Code)
		}
	}
	if rec := do(s, req{path: "/api/settings", header: map[string]string{"Authorization": "bearer " + testToken}}); rec.Code != http.StatusNotImplemented {
		t.Errorf("valid token: %d", rec.Code)
	}
	if rec := do(s, req{path: "/api/nope", header: bearer(testToken)}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown API path: %d", rec.Code)
	}
}

func signIn(t *testing.T, s *Server) *http.Cookie {
	t.Helper()
	rec := do(s, req{method: "POST", path: PathAuthCode, header: bearer(testToken)})
	if rec.Code != http.StatusOK {
		t.Fatalf("code: %d %s", rec.Code, rec.Body)
	}
	var out struct{ Code, Path string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	rec = do(s, req{path: out.Path})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("exchange: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	cs := rec.Result().Cookies()
	if len(cs) != 1 {
		t.Fatalf("cookies %v", cs)
	}
	c := cs[0]
	if c.Name != CookieName || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 7*24*3600 || c.Path != "/" {
		t.Fatalf("cookie %+v", c)
	}
	if strings.Contains(c.Value, testToken) {
		t.Fatal("cookie carries the raw token")
	}
	// The code is single use.
	if rec := do(s, req{path: out.Path}); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "expired or was already used") {
		t.Fatalf("reused code: %d", rec.Code)
	}
	return &http.Cookie{Name: c.Name, Value: c.Value}
}

func TestOneTimeCodeAndCookie(t *testing.T) {
	s, clk := newServer(t, nil)
	if rec := do(s, req{method: "POST", path: PathAuthCode}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("code without token: %d", rec.Code)
	}
	cookie := signIn(t, s)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusOK || rec.Body.String() != "<html>the app</html>" {
		t.Fatalf("UI with cookie: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s, req{path: "/api/settings", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusNotImplemented {
		t.Fatalf("API with cookie: %d", rec.Code)
	}
	// The cookie cannot mint codes or stop the daemon.
	if rec := do(s, req{method: "POST", path: PathAuthCode, cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("code with cookie: %d", rec.Code)
	}
	if rec := do(s, req{method: "POST", path: PathStop, cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stop with cookie: %d", rec.Code)
	}
	// Signed in: a stale link just goes home.
	if rec := do(s, req{path: PathAuth + "?code=deadbeef", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("stale link while signed in: %d", rec.Code)
	}
	// Survives a restart: a new server with the same token accepts it.
	s2, clk2 := newServer(t, nil)
	clk2.t.Store(clk.t.Load())
	if rec := do(s2, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusOK {
		t.Fatalf("after restart: %d", rec.Code)
	}
	// Another install's token rejects it; so does tampering.
	s3, _ := newServer(t, func(c *Config) { c.Token = otherToken })
	if rec := do(s3, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other token: %d", rec.Code)
	}
	parts := strings.Split(cookie.Value, ".")
	exp, _ := strconv.ParseInt(parts[1], 10, 64)
	forged := &http.Cookie{Name: CookieName, Value: "v1." + strconv.FormatInt(exp+3600*24*365, 10) + "." + parts[2]}
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{forged}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("extended expiry accepted: %d", rec.Code)
	}
	// Valid for 7 days, then not (L3).
	clk.add(7*24*time.Hour - time.Minute)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusOK {
		t.Fatalf("day 7: %d", rec.Code)
	}
	clk.add(2 * time.Minute)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after 7 days: %d", rec.Code)
	}
}

// TestCookieSlidingRenewal (L3): a cookie used more than a day after it
// was issued is renewed for another CookieTTL; a fresh one is not; an
// unused one expires.
func TestCookieSlidingRenewal(t *testing.T) {
	s, clk := newServer(t, nil)
	cookie := signIn(t, s)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("fresh cookie: %d, renewed %v", rec.Code, rec.Result().Cookies())
	}
	cur := cookie
	for day := 1; day <= 20; day++ { // used daily for 20 days: never signed out
		clk.add(25 * time.Hour)
		rec := do(s, req{path: "/api/days/2026-11-03", cookies: []*http.Cookie{cur}})
		if rec.Code == http.StatusUnauthorized {
			t.Fatalf("signed out on day %d", day)
		}
		got := rec.Result().Cookies()
		if len(got) != 1 || got[0].Name != CookieName || got[0].MaxAge != int(CookieTTL/time.Second) {
			t.Fatalf("day %d: renewal %v", day, got)
		}
		cur = got[0]
	}
	clk.add(CookieTTL + time.Minute)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cur}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unused for a week: %d", rec.Code)
	}
}

// A cookie minted under the former 30-day TTL is replaced on first use.
func TestLegacyLongCookieReplaced(t *testing.T) {
	s, clk := newServer(t, nil)
	long := &http.Cookie{Name: CookieName, Value: s.sessionValue(clk.now().Add(30 * 24 * time.Hour))}
	rec := do(s, req{path: "/", cookies: []*http.Cookie{long}})
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("legacy cookie: %d, %v", rec.Code, rec.Result().Cookies())
	}
}

func TestCodeExpires(t *testing.T) {
	s, clk := newServer(t, nil)
	rec := do(s, req{method: "POST", path: PathAuthCode, header: bearer(testToken)})
	var out struct{ Path string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	clk.add(61 * time.Second)
	if rec := do(s, req{path: out.Path}); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("expired code: %d", rec.Code)
	}
	for _, bad := range []string{"", "?code=", "?code=" + strings.Repeat("a", 32)} {
		if rec := do(s, req{path: PathAuth + bad}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%q: %d", bad, rec.Code)
		}
	}
}

func TestUnauthenticatedUIPage(t *testing.T) {
	s, _ := newServer(t, nil)
	for _, p := range []string{"/", "/index.html", "/assets/app.js", "/favicon.ico"} {
		rec := do(s, req{path: p})
		body := rec.Body.String()
		if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %s", p, rec.Code, rec.Header().Get("Content-Type"))
		}
		if !strings.Contains(body, "Run <code>tally open</code>") || !strings.Contains(body, "<title>tally</title>") || strings.Contains(body, "the app") {
			t.Fatalf("%s: body %s", p, body)
		}
		if strings.Contains(body, "<script") || strings.Contains(body, "<style") || strings.Contains(body, "style=") || strings.Contains(body, "http") {
			t.Fatalf("%s: page must be static and self-contained: %s", p, body)
		}
		assertSecurityHeaders(t, rec)
	}
}

func TestControlEndpoints(t *testing.T) {
	stopped := make(chan struct{})
	s, _ := newServer(t, func(c *Config) { c.OnStop = func() { close(stopped) } })
	rec := do(s, req{path: PathHealth, header: bearer(testToken)})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"v-test"`) {
		t.Fatalf("health %d %s", rec.Code, rec.Body)
	}
	if rec := do(s, req{path: PathHealth}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("health without token: %d", rec.Code)
	}
	if rec := do(s, req{method: "POST", path: PathStop, header: bearer(testToken)}); rec.Code != http.StatusAccepted {
		t.Fatalf("stop %d", rec.Code)
	}
	_ = do(s, req{method: "POST", path: PathStop, header: bearer(testToken)}) // idempotent
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("OnStop not called")
	}
	<-s.Stopped()
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{Port: 0, Token: testToken}); err == nil {
		t.Error("port 0 accepted")
	}
	if _, err := New(Config{Port: 1, Token: ""}); err == nil {
		t.Error("empty token accepted")
	}
}

func TestListen(t *testing.T) {
	busy, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if ip := busy.Addr().(*net.TCPAddr).IP; !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("bound %v", ip)
	}
	taken := busy.Addr().(*net.TCPAddr).Port
	ln, err := Listen(taken)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := ln.Addr().(*net.TCPAddr); got.Port == taken || !got.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("fallback %v", got)
	}
	// Anything but "address in use" is an error, not a silent random port.
	if ln, err := Listen(70000); err == nil {
		ln.Close()
		t.Fatal("invalid port fell back")
	}
}

// TestEndToEndOverTCP serves the full stack on a real loopback socket: the
// middleware keeps http.Flusher, so SSE works through it.
func TestEndToEndOverTCP(t *testing.T) {
	ln, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	s, err := New(Config{Port: p, Token: testToken, Version: "v"})
	if err != nil {
		t.Fatal(err)
	}
	srv := s.HTTPServer()
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = Shutdown(srv, time.Second) }()

	base := "http://127.0.0.1:" + strconv.Itoa(p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/stream", nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("stream %d %v", resp.StatusCode, resp.Header)
	}
	if err := s.Hub().WaitSubscribers(ctx, 1); err != nil {
		t.Fatal(err)
	}
	_ = s.Hub().Publish(3, apitypes.DayChangedEvent{Date: model.MustParseLocalDate("2026-11-03")})
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, "2026-11-03") {
				t.Fatalf("data %q", line)
			}
			break
		}
	}
	// localhost is redirected; the Go client follows to 127.0.0.1.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp2, err := noFollow.Get("http://localhost:" + strconv.Itoa(p) + "/")
	if err == nil {
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusTemporaryRedirect {
			t.Fatalf("localhost: %d", resp2.StatusCode)
		}
	}
}

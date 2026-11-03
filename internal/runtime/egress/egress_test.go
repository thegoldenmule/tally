package egress

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestAllowRuleMatches(t *testing.T) {
	cases := []struct {
		rule, host string
		want       bool
	}{
		{"api.github.com", "api.github.com", true},
		{"api.github.com", "API.GitHub.com.", true},
		{"api.github.com", "evil-api.github.com", false},
		{"*.githubusercontent.com", "objects.githubusercontent.com", true},
		{"*.githubusercontent.com", "githubusercontent.com", false},
		{"*.githubusercontent.com", "x.evilgithubusercontent.com", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"", "", false},
	}
	for _, c := range cases {
		if got := (AllowRule{Host: c.rule}).Matches(c.host); got != c.want {
			t.Errorf("%q matches %q = %v", c.rule, c.host, got)
		}
	}
}

func blocked(t *testing.T, err error, reason Reason) *BlockedError {
	t.Helper()
	var be *BlockedError
	if !errors.Is(err, ErrBlocked) || !errors.As(err, &be) || be.Reason != reason {
		t.Fatalf("want %s, got %v", reason, err)
	}
	return be
}

func TestClientRejectsOtherHostsAndRedirects(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.UserAgent()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://blocked.example.invalid/x", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := New([]AllowRule{{Source: "test", Host: "127.0.0.1"}})
	resp, err := c.Get(srv.URL + "/ok") // plain http is fine on loopback
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotUA != UserAgent {
		t.Fatalf("user agent %q", gotUA)
	}
	be := blocked(t, func() error { _, err := c.Get(srv.URL + "/redirect"); return err }(), ReasonHostNotAllowed)
	if be.Host != "blocked.example.invalid" || be.Source != "test" {
		t.Fatalf("blocked error %+v", be)
	}
	blocked(t, func() error { _, err := c.Get("https://localhost.invalid/"); return err }(), ReasonHostNotAllowed)
	blocked(t, func() error { _, err := New(nil).Get(srv.URL); return err }(), ReasonHostNotAllowed)
}

func TestClientRequiresHTTPS(t *testing.T) {
	c := New([]AllowRule{{Source: "calendar:1", Host: "calendar.example.com"}})
	be := blocked(t, func() error { _, err := c.Get("http://calendar.example.com/x.ics"); return err }(), ReasonInsecureScheme)
	if be.Source != "calendar:1" {
		t.Fatalf("source %q", be.Source)
	}
	for _, h := range []string{"127.0.0.1", "127.1.2.3", "::1", "localhost", "LOCALHOST."} {
		if !IsLoopback(h) {
			t.Errorf("%s is loopback", h)
		}
	}
	for _, h := range []string{"10.0.0.1", "example.com", "localhost.example.com"} {
		if IsLoopback(h) {
			t.Errorf("%s is not loopback", h)
		}
	}
}

func TestRedirectDowngradeIsBlocked(t *testing.T) {
	// CheckRedirect refuses https -> http even on the same (loopback) host.
	c := New([]AllowRule{{Source: "update", Host: "127.0.0.1"}})
	from := &http.Request{URL: &url.URL{Scheme: "https", Host: "127.0.0.1:8443", Path: "/a"}}
	to := &http.Request{URL: &url.URL{Scheme: "http", Host: "127.0.0.1:8080", Path: "/b"}}
	blocked(t, c.CheckRedirect(to, []*http.Request{from}), ReasonDowngrade)
	ok := &http.Request{URL: &url.URL{Scheme: "https", Host: "127.0.0.1:8443", Path: "/c"}}
	if err := c.CheckRedirect(ok, []*http.Request{from}); err != nil {
		t.Fatalf("https -> https refused: %v", err)
	}
	many := make([]*http.Request, 10)
	for i := range many {
		many[i] = from
	}
	blocked(t, c.CheckRedirect(ok, many), ReasonTooManyRedirects)
}

func TestRealRedirectToHTTPIsBlocked(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("plain")) }))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer tlsSrv.Close()
	c := New([]AllowRule{{Source: "test", Host: "127.0.0.1"}})
	c.Transport.(*transport).next = tlsSrv.Client().Transport // trust the test certificate
	_, err := c.Get(tlsSrv.URL + "/start")
	blocked(t, err, ReasonDowngrade)
}

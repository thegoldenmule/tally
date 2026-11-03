package egress

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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
	resp, err := c.Get(srv.URL + "/ok")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotUA != UserAgent {
		t.Fatalf("user agent %q", gotUA)
	}
	if _, err := c.Get(srv.URL + "/redirect"); !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "blocked.example.invalid") {
		t.Fatalf("redirect not blocked: %v", err)
	}
	if _, err := c.Get("http://localhost.invalid/"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("other host not blocked: %v", err)
	}
	if _, err := New(nil).Get(srv.URL); !errors.Is(err, ErrBlocked) {
		t.Fatalf("empty allowlist allowed a request: %v", err)
	}
}

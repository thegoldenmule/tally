// Package egress is the allowlisted HTTP client (contract C6, PLAN.md
// §10.6). Every outbound request in tally goes through a client from [New]:
// the calendar sources (WP F), the update source (WP G) and backfill (WP K).
//
// The client enforces the allowlist in its Transport (every request,
// including each redirect hop) and in CheckRedirect (so a redirect to a
// disallowed host fails before it is followed). WP D owns this package and may
// harden it (for example dial-time checks), but must keep the API.
package egress

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// AllowRule allows one host pattern for one source.
type AllowRule struct {
	// Source names the owner, e.g. "update" or "calendar:<id>"; for logs and
	// error messages only.
	Source string
	// Host is an exact host name ("api.github.com", "127.0.0.1") or a
	// suffix wildcard "*.githubusercontent.com", which matches any subdomain
	// but not the apex. Matching is case-insensitive and ignores the port.
	Host string
}

// Matches reports whether host (without port) is allowed by r.
func (r AllowRule) Matches(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	pat := strings.ToLower(r.Host)
	if suffix, ok := strings.CutPrefix(pat, "*."); ok {
		return strings.HasSuffix(host, "."+suffix) && len(host) > len(suffix)+1
	}
	return host == pat && host != ""
}

// ErrBlocked is returned (wrapped in *url.Error by net/http) for requests to
// hosts no rule allows.
var ErrBlocked = errors.New("egress: host not allowed")

// UserAgent is sent when a request has no User-Agent; G sets "tally/<version>".
var UserAgent = "tally"

// New returns a client that only talks to hosts matched by rules. It uses
// http.DefaultTransport underneath and sends no identifying headers beyond
// User-Agent. The rules slice is copied.
func New(rules []AllowRule) *http.Client {
	rs := append([]AllowRule(nil), rules...)
	return &http.Client{
		Transport: &transport{rules: rs, next: http.DefaultTransport},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("egress: stopped after 10 redirects")
			}
			return check(rs, req)
		},
	}
}

type transport struct {
	rules []AllowRule
	next  http.RoundTripper
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := check(t.rules, req); err != nil {
		return nil, err
	}
	if req.Header.Get("User-Agent") == "" {
		req = req.Clone(req.Context())
		req.Header.Set("User-Agent", UserAgent)
	}
	return t.next.RoundTrip(req)
}

func check(rules []AllowRule, req *http.Request) error {
	host := req.URL.Hostname()
	for _, r := range rules {
		if r.Matches(host) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrBlocked, host)
}

// Package egress is the allowlisted HTTP client (contract C6, PLAN.md
// §10.6). Every outbound request in tally goes through a client from [New]:
// the calendar sources (WP F), the update source (WP G) and backfill (WP K).
//
// The client enforces, on every request and every redirect hop (in its
// Transport and again in CheckRedirect, so a bad redirect fails before it is
// followed):
//   - the host must match one of the rules;
//   - the scheme must be https, except for loopback hosts (127.0.0.0/8, ::1,
//     localhost), which tests and local servers use over plain http. A
//     redirect from https to http is refused even on the same host.
//
// Refusals are [*BlockedError] values that wrap [ErrBlocked]. WP D owns this
// package and may harden it (for example dial-time checks), but must keep the API.
package egress

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// AllowRule allows one host pattern for one source.
type AllowRule struct {
	// Source names the owner, e.g. "update" or "calendar:<id>"; it is
	// reported in [BlockedError] and logs.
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

// ErrBlocked matches every [*BlockedError] with errors.Is. net/http wraps
// it in *url.Error, which errors.Is and errors.As see through.
var ErrBlocked = errors.New("egress: request blocked")

// Reason says why a request was blocked.
type Reason string

// Reason values.
const (
	// ReasonHostNotAllowed: no rule matches the host.
	ReasonHostNotAllowed Reason = "host_not_allowed"
	// ReasonInsecureScheme: http (or another scheme) to a non-loopback host.
	ReasonInsecureScheme Reason = "insecure_scheme"
	// ReasonDowngrade: a redirect from https to http.
	ReasonDowngrade Reason = "https_downgrade"
	// ReasonTooManyRedirects: more than 10 redirects.
	ReasonTooManyRedirects Reason = "too_many_redirects"
)

// BlockedError describes a refused request.
type BlockedError struct {
	Host string
	// Source is the Source of the client's rules (clients are built per
	// source; with mixed sources it is the matching rule's, or "" if none).
	Source string
	Reason Reason
}

func (e *BlockedError) Error() string {
	src := ""
	if e.Source != "" {
		src = " for " + e.Source
	}
	return fmt.Sprintf("egress: request to %q blocked%s: %s", e.Host, src, e.Reason)
}

// Unwrap makes errors.Is(err, ErrBlocked) true.
func (e *BlockedError) Unwrap() error { return ErrBlocked }

// UserAgent is sent when a request has no User-Agent; G sets "tally/<version>".
var UserAgent = "tally"

// New returns a client that only talks to hosts matched by rules, over https
// (http only for loopback). It uses http.DefaultTransport underneath and
// sends no identifying headers beyond User-Agent. The rules slice is copied.
func New(rules []AllowRule) *http.Client {
	rs := append([]AllowRule(nil), rules...)
	return &http.Client{
		Transport: &transport{rules: rs, next: http.DefaultTransport},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return &BlockedError{Host: req.URL.Hostname(), Source: sourceOf(rs, req.URL.Hostname()), Reason: ReasonTooManyRedirects}
			}
			if prev := via[len(via)-1]; prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
				return &BlockedError{Host: req.URL.Hostname(), Source: sourceOf(rs, req.URL.Hostname()), Reason: ReasonDowngrade}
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
	var match *AllowRule
	for i := range rules {
		if rules[i].Matches(host) {
			match = &rules[i]
			break
		}
	}
	if match == nil {
		return &BlockedError{Host: host, Source: sourceOf(rules, host), Reason: ReasonHostNotAllowed}
	}
	if req.URL.Scheme != "https" && !(req.URL.Scheme == "http" && IsLoopback(host)) {
		return &BlockedError{Host: host, Source: match.Source, Reason: ReasonInsecureScheme}
	}
	return nil
}

// sourceOf returns the matching rule's Source, else the common Source of all
// rules, else "".
func sourceOf(rules []AllowRule, host string) string {
	for _, r := range rules {
		if r.Matches(host) {
			return r.Source
		}
	}
	if len(rules) == 0 {
		return ""
	}
	for _, r := range rules[1:] {
		if r.Source != rules[0].Source {
			return ""
		}
	}
	return rules[0].Source
}

// IsLoopback reports whether host is localhost or a loopback IP literal.
func IsLoopback(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

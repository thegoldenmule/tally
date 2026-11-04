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
// The underlying transport hardens this at dial time (dial.go):
//   - environment proxies (HTTP_PROXY, HTTPS_PROXY) are ignored, so nothing
//     reaches a host that no rule names;
//   - the dialed host is checked against the rules again, and the address it
//     resolves to must be acceptable: never unspecified, link-local
//     (169.254.0.0/16 includes cloud metadata endpoints) or multicast, and
//     loopback only when the host itself is a loopback name or literal (so an
//     allowed public name cannot be rebound to tally's own daemon), and
//     private (RFC 1918, ULA) only when the rule's host is an IP literal or a
//     .local/.lan name, or the rule sets [AllowRule.AllowPrivate] (a
//     self-hosted CalDAV server on the LAN under a normal DNS name);
//   - the connection goes to the vetted IP, not to a second DNS answer;
//   - TLS 1.2 is the minimum.
//
// Refusals are [*BlockedError] values that wrap [ErrBlocked].
package egress

import (
	"errors"
	"fmt"
	"io"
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
	// AllowPrivate lets a public-looking name resolve to a private address
	// (RFC 1918 IPv4, IPv6 ULA fc00::/7), for a self-hosted server on the
	// LAN reached by a normal DNS name. Without it, private addresses are
	// allowed only when Host is an IP literal or ends in .local or .lan.
	AllowPrivate bool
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
	// ReasonAddressNotAllowed: the host resolved to an address egress never
	// dials (link-local, unspecified, multicast, or loopback for a
	// non-loopback name). Added by the dial-time hardening.
	ReasonAddressNotAllowed Reason = "address_not_allowed"
)

// BlockedError describes a refused request.
type BlockedError struct {
	Host string
	// Source is the Source of the client's rules (clients are built per
	// source; with mixed sources it is the matching rule's, or "" if none).
	Source string
	Reason Reason
}

// Error describes what was blocked, for which source and why.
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
// (http only for loopback). Underneath is a dedicated transport with the
// dial-time checks (no environment proxy; see the package doc); it sends no
// identifying headers beyond User-Agent. The rules slice is copied.
func New(rules []AllowRule) *http.Client {
	rs := append([]AllowRule(nil), rules...)
	return &http.Client{
		Transport: &transport{rules: rs, next: baseTransport(rs), max: DefaultMaxResponseBytes},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return &BlockedError{Host: req.URL.Hostname(), Source: sourceOf(rs, req.URL.Hostname()), Reason: ReasonTooManyRedirects}
			}
			if prev := via[len(via)-1]; prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
				return &BlockedError{Host: req.URL.Hostname(), Source: sourceOf(rs, req.URL.Hostname()), Reason: ReasonDowngrade}
			}
			if err := check(rs, req); err != nil {
				return err
			}
			// net/http sets Referer to the previous URL, which for a calendar
			// is the secret ICS URL; never send it. Credentials never follow
			// a redirect to another host (net/http's own rule is laxer for
			// subdomains).
			req.Header.Del("Referer")
			if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
}

// DefaultMaxResponseBytes caps every response body read through a client
// from [New] (the largest legitimate download is a release archive,
// update.MaxAssetSize). [Limit] lowers it per client.
const DefaultMaxResponseBytes = 256 << 20

// ErrResponseTooLarge is returned by a response body read past the
// client's cap.
var ErrResponseTooLarge = errors.New("egress: response body too large")

// Limit sets the response body cap of a client from [New] to max bytes
// (for example a CalDAV client, whose library reads multistatus bodies
// whole) and returns c. A read past the cap fails with
// [ErrResponseTooLarge]. Other clients are returned unchanged.
func Limit(c *http.Client, max int64) *http.Client {
	if t, ok := c.Transport.(*transport); ok && max > 0 {
		cp := *t
		cp.max = max
		c.Transport = &cp
	}
	return c
}

type transport struct {
	rules []AllowRule
	next  http.RoundTripper
	max   int64 // response body cap
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := check(t.rules, req); err != nil {
		return nil, err
	}
	if req.Header.Get("User-Agent") == "" {
		req = req.Clone(req.Context())
		req.Header.Set("User-Agent", UserAgent)
	}
	res, err := t.next.RoundTrip(req)
	if err != nil || t.max <= 0 {
		return res, err
	}
	if res.ContentLength > t.max {
		_ = res.Body.Close()
		return nil, fmt.Errorf("%w: %d bytes announced, limit %d", ErrResponseTooLarge, res.ContentLength, t.max)
	}
	res.Body = &capped{rc: res.Body, left: t.max}
	return res, nil
}

// capped fails a read past its limit instead of silently truncating, so
// a cut-off body is never parsed as a whole one.
type capped struct {
	rc   io.ReadCloser
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// One more byte tells a body of exactly the limit from a longer
		// one. p is never passed through here: a body may return (0, nil)
		// and then more data, so probe until a byte (too large) or an
		// error (EOF: exactly at the limit) comes back.
		var one [1]byte
		for {
			n, err := c.rc.Read(one[:])
			if n > 0 {
				return 0, ErrResponseTooLarge
			}
			if err != nil {
				return 0, err
			}
		}
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.rc.Read(p)
	c.left -= int64(n)
	return n, err
}

func (c *capped) Close() error { return c.rc.Close() }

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

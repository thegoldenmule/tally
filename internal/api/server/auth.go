package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Auth parameters (PLAN.md §10.5).
const (
	// CookieName is the browser session cookie.
	CookieName = "tally_session"
	// CookieTTL is how long a session cookie is valid after it was issued
	// or last renewed. Use renews it ([CookieRenewAfter]), so a browser in
	// use stays signed in while a cookie copied elsewhere (cookies are not
	// port-scoped: any local server on 127.0.0.1 sees it) dies within a
	// week of the last use.
	CookieTTL = 7 * 24 * time.Hour
	// CookieRenewAfter is how old a valid cookie must be before an
	// authenticated request gets a fresh one (sliding expiry), so renewal
	// costs at most one Set-Cookie a day.
	CookieRenewAfter = 24 * time.Hour
	// CodeTTL is how long a one-time code from POST /auth/code is valid.
	CodeTTL = 60 * time.Second
	// maxCodes bounds outstanding codes (only the bearer holder can mint them).
	maxCodes = 64
)

func tokenEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// codeStore holds outstanding one-time codes.
type codeStore struct {
	mu    sync.Mutex
	now   func() time.Time
	codes map[string]time.Time
}

func newCodeStore(now func() time.Time) *codeStore {
	return &codeStore{now: now, codes: map[string]time.Time{}}
}

// issue returns a fresh 128-bit code and its expiry.
func (c *codeStore) issue() (string, time.Time, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	code := hex.EncodeToString(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, exp := range c.codes {
		if !now.Before(exp) {
			delete(c.codes, k)
		}
	}
	if len(c.codes) >= maxCodes {
		// Drop the oldest; codes are cheap to re-issue.
		var oldest string
		for k, exp := range c.codes {
			if oldest == "" || exp.Before(c.codes[oldest]) {
				oldest = k
			}
		}
		delete(c.codes, oldest)
	}
	exp := now.Add(CodeTTL)
	c.codes[code] = exp
	return code, exp, nil
}

// redeem consumes code; it succeeds once, within CodeTTL.
func (c *codeStore) redeem(code string) bool {
	if len(code) != 32 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.codes[code]
	if !ok {
		return false
	}
	delete(c.codes, code)
	return c.now().Before(exp)
}

// cookieMAC is the HMAC-SHA256, keyed by session.key, of the cookie's
// version and expiry. session.key is stable, so cookies stay valid across
// restarts and updates; rotating it (POST /auth/sign-out-all) invalidates
// every cookie at once. It is not auth.token, so a cookie leaked to another
// local server (cookies are not port-scoped) never says anything about the
// CLI token, and can be revoked without changing it.
func (s *Server) cookieMAC(exp int64) string {
	s.keyMu.RLock()
	key := s.sessionKey
	s.keyMu.RUnlock()
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("tally-session-v1|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

// sessionValue is "v1.<unix expiry>.<hex hmac>".
func (s *Server) sessionValue(exp time.Time) string {
	e := exp.Unix()
	return "v1." + strconv.FormatInt(e, 10) + "." + s.cookieMAC(e)
}

func (s *Server) cookieOK(r *http.Request) bool {
	_, ok := s.cookieExpiry(r)
	return ok
}

// cookieExpiry returns the expiry of the request's valid session cookie.
func (s *Server) cookieExpiry(r *http.Request) (time.Time, bool) {
	now := s.cfg.Now()
	for _, c := range r.CookiesNamed(CookieName) {
		parts := strings.Split(c.Value, ".")
		if len(parts) != 3 || parts[0] != "v1" {
			continue
		}
		exp, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || now.Unix() >= exp {
			continue
		}
		want := s.cookieMAC(exp)
		if hmac.Equal([]byte(parts[2]), []byte(want)) {
			return time.Unix(exp, 0), true
		}
	}
	return time.Time{}, false
}

// renewCookie sets a fresh session cookie on w when the request's valid
// cookie is older than [CookieRenewAfter] (sliding expiry), or expires
// later than [CookieTTL] from now (a cookie issued under the former 30-day
// TTL is replaced on its first use).
func (s *Server) renewCookie(w http.ResponseWriter, exp time.Time) {
	left := exp.Sub(s.cfg.Now())
	if left > CookieTTL-CookieRenewAfter && left <= CookieTTL {
		return
	}
	s.setSessionCookie(w)
}

// setSessionCookie sets a session cookie valid for [CookieTTL].
func (s *Server) setSessionCookie(w http.ResponseWriter) {
	exp := s.cfg.Now().Add(CookieTTL)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    s.sessionValue(exp),
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(CookieTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// handleAuthCode issues a one-time code (bearer only, see authenticate).
func (s *Server) handleAuthCode(w http.ResponseWriter, r *http.Request) {
	code, exp, err := s.codes.issue()
	if err != nil {
		problem(w, http.StatusInternalServerError, "could not create a code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "expires_at": exp.UTC(), "path": PathAuth + "?code=" + code})
}

// handleSignOutAll rotates the session key (bearer only): every browser
// session cookie stops working; outstanding one-time codes are dropped too.
func (s *Server) handleSignOutAll(w http.ResponseWriter, r *http.Request) {
	if s.cfg.RotateSessionKey == nil {
		problem(w, http.StatusNotImplemented, "session key rotation is not configured")
		return
	}
	key, err := s.cfg.RotateSessionKey()
	if err != nil || len(key) < 32 {
		problem(w, http.StatusInternalServerError, "could not rotate the session key")
		return
	}
	s.keyMu.Lock()
	s.sessionKey = key
	s.keyMu.Unlock()
	s.codes.mu.Lock()
	clear(s.codes.codes)
	s.codes.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"signed_out": true})
}

// handleAuth exchanges a code for the session cookie and redirects to /.
func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	if s.codes.redeem(r.URL.Query().Get("code")) {
		s.setSessionCookie(w)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if s.cookieOK(r) {
		// A reloaded or reused link while already signed in.
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	signInPage(w, http.StatusUnauthorized, "That sign-in link has expired or was already used.")
}

// signInPage is the static page for unauthenticated UI requests. It has no
// scripts or inline styles (the CSP forbids them) and loads nothing.
func signInPage(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	extra := ""
	if reason != "" {
		extra = "<p><strong>" + html.EscapeString(reason) + "</strong></p>\n"
	}
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>tally</title></head>
<body>
<h1>tally</h1>
` + extra + `<p>Run <code>tally open</code> in a terminal to open the tally UI.</p>
<p>tally runs only on this computer. To keep other websites and other local programs from reading your timesheet, the UI needs a sign-in cookie, and only the <code>tally</code> command on this machine can hand one out. <code>tally open</code> opens this page with a one-time link that sets the cookie; it then lasts 7 days after you last used the UI.</p>
</body>
</html>
`))
}

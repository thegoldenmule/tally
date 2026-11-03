package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestSessionKeyIsSeparateAndRotatable(t *testing.T) {
	key1 := strings.Repeat("a", 64)
	key2 := strings.Repeat("b", 64)
	s, _ := newServer(t, func(c *Config) {
		c.SessionKey = key1
		c.RotateSessionKey = func() (string, error) { return key2, nil }
	})
	cookie := signIn(t, s)

	// The cookie depends on session.key, not on auth.token.
	sameKeyOtherToken, _ := newServer(t, func(c *Config) { c.Token = otherToken; c.SessionKey = key1 })
	if rec := do(sameKeyOtherToken, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusOK {
		t.Fatalf("same session key, other token: %d", rec.Code)
	}
	sameTokenOtherKey, _ := newServer(t, func(c *Config) { c.SessionKey = key2 })
	if rec := do(sameTokenOtherKey, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("same token, other session key: %d", rec.Code)
	}

	// Sign out everywhere: bearer only, then the old cookie is dead.
	if rec := do(s, req{method: "POST", path: PathSignOutAll, cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("sign-out-all with a cookie: %d", rec.Code)
	}
	if rec := do(s, req{method: "POST", path: PathSignOutAll, header: bearer(testToken)}); rec.Code != http.StatusOK {
		t.Fatalf("sign-out-all: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{cookie}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie after rotation: %d", rec.Code)
	}
	fresh := signIn(t, s)
	if rec := do(s, req{path: "/", cookies: []*http.Cookie{fresh}}); rec.Code != http.StatusOK {
		t.Fatalf("new cookie: %d", rec.Code)
	}
	plain, _ := newServer(t, nil)
	if rec := do(plain, req{method: "POST", path: PathSignOutAll, header: bearer(testToken)}); rec.Code != http.StatusNotImplemented {
		t.Fatalf("rotation not configured: %d", rec.Code)
	}
}

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
)

// TestActorHeader: X-Tally-Actor sets the request's actor only with the
// bearer token. mcp and cli are accepted; any other value is a 400 problem;
// on a cookie request the header is ignored (always the user).
func TestActorHeader(t *testing.T) {
	s, _ := newServer(t, nil)
	var seen events.Actor
	h := s.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = events.ActorFrom(r.Context())
		_, _ = io.WriteString(w, "ok")
	}))
	cookie := signIn(t, s)
	serve := func(path string, hdr map[string]string, withCookie bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Host = host
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		if withCookie {
			r.AddCookie(cookie)
		}
		seen = ""
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	with := func(base map[string]string, actor string) map[string]string {
		m := map[string]string{HeaderActor: actor}
		for k, v := range base {
			m[k] = v
		}
		return m
	}

	for _, tc := range []struct {
		name       string
		path       string
		hdr        map[string]string
		cookie     bool
		wantStatus int
		wantActor  events.Actor
	}{
		{"bearer, no header", "/api/entries", bearer(testToken), false, 200, events.ActorUser},
		{"bearer, mcp", "/api/entries", with(bearer(testToken), "mcp"), false, 200, events.ActorMCP},
		{"bearer, cli", "/api/entries", with(bearer(testToken), "cli"), false, 200, events.ActorCLI},
		{"bearer, mcp, control", "/control/health", with(bearer(testToken), "mcp"), false, 200, events.ActorMCP},
		{"bearer, foo", "/api/entries", with(bearer(testToken), "foo"), false, 400, ""},
		{"bearer, user", "/api/entries", with(bearer(testToken), "user"), false, 400, ""},
		{"bearer, daemon", "/api/entries", with(bearer(testToken), "daemon"), false, 400, ""},
		{"bearer, MCP", "/api/entries", with(bearer(testToken), "MCP"), false, 400, ""},
		{"bearer, empty", "/api/entries", with(bearer(testToken), ""), false, 400, ""},
		{"bearer, foo, control", "/control/health", with(bearer(testToken), "foo"), false, 400, ""},
		{"cookie, no header", "/api/entries", nil, true, 200, events.ActorUser},
		{"cookie, mcp", "/api/entries", map[string]string{HeaderActor: "mcp"}, true, 200, events.ActorUser},
		{"cookie, foo", "/api/entries", map[string]string{HeaderActor: "foo"}, true, 200, events.ActorUser},
		{"wrong bearer, cookie, mcp", "/api/entries", with(bearer(otherToken), "mcp"), true, 200, events.ActorUser},
		{"nothing, mcp", "/api/entries", map[string]string{HeaderActor: "mcp"}, false, 401, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(tc.path, tc.hdr, tc.cookie)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if seen != tc.wantActor {
				t.Fatalf("actor %q, want %q", seen, tc.wantActor)
			}
			if tc.wantStatus == 400 {
				var p struct {
					Status int
					Detail string
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Status != 400 || p.Detail == "" ||
					rec.Header().Get("Content-Type") != "application/problem+json" {
					t.Fatalf("400 problem %q %s (%v)", rec.Header().Get("Content-Type"), rec.Body, err)
				}
			}
		})
	}
}

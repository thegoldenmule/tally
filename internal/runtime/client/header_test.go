package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime"
)

// TestSetHeaderAndDoJSONHeader: SetHeader adds a header to every request
// (and an empty value removes it), DoJSONHeader adds per-request headers
// and returns the response headers on success and on a non-2xx status, and
// neither can replace Authorization or Content-Type.
func TestSetHeaderAndDoJSONHeader(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("ETag", `"7"`)
		if r.URL.Path == "/fail" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 409, "detail": "stale"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "yes"})
	}))
	defer srv.Close()
	c := &Client{Info: runtime.DaemonInfo{Port: srv.Listener.Addr().(*net.TCPAddr).Port}, token: "tok", http: srv.Client()}
	ctx := context.Background()

	// No extra header by default.
	if err := c.Do(ctx, http.MethodGet, "/x", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := got[HeaderActor]; ok {
		t.Fatalf("unexpected %s: %v", HeaderActor, got)
	}

	c.SetHeader(HeaderActor, "mcp")
	c.SetHeader("Authorization", "Bearer other") // cannot override the token
	var out map[string]string
	if err := c.DoJSON(ctx, http.MethodPost, "/x", map[string]int{"a": 1}, &out); err != nil || out["ok"] != "yes" {
		t.Fatalf("%v %v", out, err)
	}
	if got.Get(HeaderActor) != "mcp" || got.Get("Authorization") != "Bearer tok" || got.Get("Content-Type") != "application/json" {
		t.Fatalf("request headers %v", got)
	}

	h, err := c.DoJSONHeader(ctx, http.MethodPut, "/x", http.Header{"if-match": {`"6"`}}, map[string]int{"a": 1}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if h.Get("ETag") != `"7"` || got.Get("If-Match") != `"6"` || got.Get(HeaderActor) != "mcp" {
		t.Fatalf("response %v, request %v", h, got)
	}

	h, err = c.DoJSONHeader(ctx, http.MethodGet, "/fail", nil, nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusConflict || se.Detail != "stale" || h.Get("ETag") != `"7"` {
		t.Fatalf("non-2xx: %v %v", h, err)
	}

	c.SetHeader(HeaderActor, "")
	if err := c.Do(ctx, http.MethodGet, "/x", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := got[HeaderActor]; ok {
		t.Fatalf("%s not removed: %v", HeaderActor, got)
	}
}

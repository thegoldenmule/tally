package system_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/thegoldenmule/tally/internal/api/system"
)

// fakeCodex is a system.Codex: an MCP state and the errors SetMCP returns.
type fakeCodex struct {
	st      system.CodexIntegration
	err     error
	started chan struct{}
	gate    chan struct{}
	set     []string
}

func (f *fakeCodex) Status(context.Context) (system.CodexIntegration, error) { return f.st, nil }

func (f *fakeCodex) SetMCP(_ context.Context, register, replace bool) error {
	if f.gate != nil {
		f.started <- struct{}{}
		<-f.gate
	}
	f.set = append(f.set, fmt.Sprintf("register=%v replace=%v", register, replace))
	if f.err != nil {
		return f.err
	}
	if register {
		f.st.MCP.State = "registered"
	} else {
		f.st.MCP.State = "not_registered"
	}
	return nil
}

func TestCodexIntegration(t *testing.T) {
	_, api := humatest.New(t)
	f := &fakeCodex{st: system.CodexIntegration{
		Reader: system.CodexReader{Enabled: true, Running: true, Home: "/h", HomeFound: true, Threads: 2, NewestCLIVersion: "0.170.0",
			TestedCLIVersion: "0.169.0", VersionUntested: true},
		MCP: system.CodexMCP{State: "not_registered", Command: "/d/bin/tally"},
	}}
	system.Register(api, system.Deps{Codex: f})

	resp := api.Get("/api/integrations/codex")
	if resp.Code != 200 {
		t.Fatalf("get: %d %s", resp.Code, resp.Body)
	}
	got := decode[system.CodexIntegration](t, resp.Body.Bytes())
	if !got.Reader.VersionUntested || got.Reader.Threads != 2 || got.MCP.State != "not_registered" || got.MCP.Args == nil {
		t.Fatalf("status %+v", got)
	}
	if !strings.Contains(resp.Body.String(), `"args":[]`) {
		t.Fatalf("args must be an array, never null: %s", resp.Body)
	}

	resp = api.Post("/api/integrations/codex/mcp", map[string]any{"action": "register"})
	if resp.Code != 200 || decode[system.CodexIntegration](t, resp.Body.Bytes()).MCP.State != "registered" {
		t.Fatalf("register: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/integrations/codex/mcp", map[string]any{"action": "unregister", "replace": true}); resp.Code != 200 {
		t.Fatalf("unregister: %d %s", resp.Code, resp.Body)
	}
	if want := []string{"register=true replace=false", "register=false replace=true"}; !reflect.DeepEqual(f.set, want) {
		t.Fatalf("calls %q", f.set)
	}
	if resp := api.Post("/api/integrations/codex/mcp", map[string]any{"action": "toggle"}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad action: %d %s", resp.Code, resp.Body)
	}

	for _, c := range []struct {
		err  error
		code int
		want string
	}{
		{system.ErrCodexCLIMissing, http.StatusFailedDependency, `"code":"codex_cli_missing"`},
		{fmt.Errorf("%w (/opt/x)", system.ErrCodexForeign), http.StatusConflict, `"code":"codex_mcp_foreign"`},
		{errors.New("codexcli: codex mcp add: exit status 1"), http.StatusFailedDependency, `"code":"codex_action_failed"`},
		{fmt.Errorf("%w: lock held", system.ErrCodexBusy), http.StatusConflict, "another Codex action is running"},
	} {
		f.err = c.err
		resp := api.Post("/api/integrations/codex/mcp", map[string]any{"action": "register"})
		if resp.Code != c.code || !strings.Contains(resp.Body.String(), c.want) {
			t.Fatalf("%v: %d %s", c.err, resp.Code, resp.Body)
		}
	}

	// A second action while one runs is a 409.
	f.err, f.started, f.gate = nil, make(chan struct{}), make(chan struct{})
	done := make(chan int)
	go func() { done <- api.Post("/api/integrations/codex/mcp", map[string]any{"action": "register"}).Code }()
	<-f.started
	if resp := api.Post("/api/integrations/codex/mcp", map[string]any{"action": "unregister"}); resp.Code != http.StatusConflict {
		t.Fatalf("while busy: %d %s", resp.Code, resp.Body)
	}
	close(f.gate)
	if code := <-done; code != 200 {
		t.Fatalf("first action: %d", code)
	}
}

func TestCodexStubWithoutDeps(t *testing.T) {
	_, api := humatest.New(t)
	system.Register(api, system.Deps{})
	if resp := api.Get("/api/integrations/codex"); resp.Code != http.StatusNotImplemented {
		t.Fatalf("get: %d", resp.Code)
	}
	if resp := api.Post("/api/integrations/codex/mcp", map[string]any{"action": "register"}); resp.Code != http.StatusNotImplemented {
		t.Fatalf("post: %d", resp.Code)
	}
}

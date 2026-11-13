package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
)

// canary marks every value no tool may return (docs/MCP-PLAN.md §7 item 1).
const canary = "CANARY-7c1e"

// privacyProbe calls tools against the canary day (meeting-overlap,
// 2026-11-02) and returns their results. Tool files register probes in
// their test's init, so every tool's output is checked: the read tools
// below, and each write tool's result from the packages that add them.
type privacyProbe struct {
	name string
	run  func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult
}

var privacyProbes []privacyProbe

func init() {
	one := func(tool string, args map[string]any) func(*testing.T, *mcp.ClientSession) []*mcp.CallToolResult {
		return func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			return []*mcp.CallToolResult{call(t, cs, tool, args)}
		}
	}
	privacyProbes = append(privacyProbes,
		privacyProbe{"status", one("status", nil)},
		privacyProbe{"get_day summary", one("get_day", map[string]any{"date": "2026-11-02"})},
		privacyProbe{"get_day full", one("get_day", map[string]any{"date": "2026-11-02", "detail": "full"})},
		privacyProbe{"get_week", one("get_week", map[string]any{"date": "2026-11-02"})},
		privacyProbe{"list_projects", one("list_projects", map[string]any{"include_archived": true})},
		privacyProbe{"list_rules", one("list_rules", nil)},
		privacyProbe{"test_rule (every rule)", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			var out []*mcp.CallToolResult
			for _, r := range ok[rulesOut](t, cs, "list_rules", nil).Rules {
				out = append(out, call(t, cs, "test_rule", map[string]any{"rule_id": r.ID, "date": "2026-11-02"}))
			}
			return out
		}},
	)
}

// TestPrivacyCanary stages a day whose hook records carry canary prompt,
// command and assistant-message text, whose meetings have canary meeting
// URLs and organizer addresses, whose repo has a canary e-mail and remote,
// and whose identity.emails setting holds a canary address. The canaries are
// checked to be in the database and the raw API where expected; then no
// byte of any tool result may contain one.
func TestPrivacyCanary(t *testing.T) {
	t.Parallel()
	sc := loadScenario(t, "meeting-overlap")
	for i := range sc.Inputs.Meetings {
		sc.Inputs.Meetings[i].MeetingURL = "https://meet.example/x?pwd=" + canary
		sc.Inputs.Meetings[i].Organizer = "organizer-" + canary + "@example.com"
	}
	// The user's own addresses (identity.emails) are in every DayModel's
	// settings snapshot.
	sc.Settings.Identity.Emails = append(sc.Settings.Identity.Emails, "me-"+canary+"@example.com")
	for i := range sc.Inputs.Repos {
		sc.Inputs.Repos[i].UserEmail = canary + "@example.com"
		sc.Inputs.Repos[i].RemoteURL = "git@example.com:" + canary + ".git"
	}
	f := serveScenario(t, sc, func(p runtime.Paths) error { return stageCanarySpool(sc.Dir, p) })
	ctx := context.Background()

	// The canaries are really there: the test would prove nothing otherwise.
	var n int
	if err := f.d.Wired.Store.WriteDB().QueryRowContext(ctx, `SELECT count(*) FROM blobs WHERE CAST(bytes AS TEXT) LIKE '%'||?||'%'`, canary).Scan(&n); err != nil || n == 0 {
		t.Fatalf("no canary blob text stored (%d, %v)", n, err)
	}
	for _, c := range []struct{ path, want string }{
		{"/api/days/2026-11-02", "pwd=" + canary},
		{"/api/days/2026-11-02", "me-" + canary},
		{"/api/repos", canary + "@example.com"},
		{"/api/repos", canary + ".git"},
		{"/api/settings", "me-" + canary},
		{"/api/events?limit=1000", "organizer-" + canary},
	} {
		if b := rawGet(t, f, c.path); !bytes.Contains(b, []byte(c.want)) {
			t.Fatalf("GET %s has no %q: the test setup is broken", c.path, c.want)
		}
	}

	cs := session(t, f.server("v"))
	for _, probe := range privacyProbes {
		for _, res := range probe.run(t, cs) {
			b, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Errorf("%s: isError: %s", probe.name, b)
			}
			if bytes.Contains(b, []byte(canary)) {
				t.Errorf("%s returns a canary: %s", probe.name, b)
			}
		}
	}
}

// stageCanarySpool copies the scenario's spool records into the data dir
// with every record's text fields set to canaries.
func stageCanarySpool(dir string, p runtime.Paths) error {
	files, err := filepath.Glob(filepath.Join(dir, "spool", "*.json"))
	if err != nil {
		return err
	}
	incoming := filepath.Join(p.Spool, spool.IncomingDir)
	if err := os.MkdirAll(incoming, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var rec map[string]any
		if err := json.Unmarshal(b, &rec); err != nil {
			return err
		}
		rec["text"] = map[string]any{
			string(spool.TextPrompt):               "prompt " + canary,
			string(spool.TextCommand):              "command " + canary,
			string(spool.TextLastAssistantMessage): "message " + canary,
		}
		out, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(incoming, rec["id"].(string)+".json"), out, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func rawGet(t *testing.T, f fixture, path string) []byte {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, f.d.Client.BaseURL()+path, nil)
	req.Header.Set("Authorization", "Bearer "+f.d.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return b
}

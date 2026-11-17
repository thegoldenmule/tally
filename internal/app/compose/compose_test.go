package compose_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/store"
)

type daemon struct {
	t      *testing.T
	p      runtime.Paths
	c      *client.Client
	token  string
	wired  *compose.Daemon
	plugin *plugintest.Fake
}

// start runs the composed daemon in process on a temp data dir
// (composetest.Start; it stops at the end of the test).
func start(t *testing.T, p runtime.Paths, now func() time.Time) *daemon {
	t.Helper()
	cd := composetest.Start(t, p, now)
	return &daemon{t: t, p: p, c: cd.Client, token: cd.Token, wired: cd.Wired, plugin: cd.Plugin}
}

func (d *daemon) get(path string, out any) error {
	return d.c.Do(context.Background(), http.MethodGet, path, out)
}

func (d *daemon) raw(path string) (int, []byte) {
	req, _ := http.NewRequest(http.MethodGet, d.c.BaseURL()+path, nil)
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// waitDay polls GET /api/days/{date} until its inputs hash is want's.
func (d *daemon) waitDay(date model.LocalDate, want string) model.DayModel {
	d.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var got model.DayModel
	for {
		got = model.DayModel{}
		if err := d.get("/api/days/"+date.String(), &got); err != nil {
			d.t.Fatal(err)
		}
		if got.InputsHash == want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestDaemonServesScenarioDays is the Phase 3 E2E smoke in process: every
// C5 day scenario's events and spool records go into a fresh data dir,
// the composed daemon ingests the spool, and GET /api/days/{date} must be
// the engine's DayModel for inputs.json and expected.json byte for byte,
// for all 18 scenarios (commits come from the commits projection).
func TestDaemonServesScenarioDays(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	all, err := scenario.All(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range all {
		t.Run(sc.Name, func(t *testing.T) {
			t.Parallel()
			p := runtime.NewPaths(t.TempDir(), "")
			if err := scenario.Stage(context.Background(), sc, p); err != nil {
				t.Fatal(err)
			}
			now := sc.Date.AddDays(-1).Start(time.UTC)
			d := start(t, p, func() time.Time { return now })
			want, err := sc.Want(now)
			if err != nil {
				t.Fatal(err)
			}
			got := d.waitDay(sc.Date, want.InputsHash)
			if got.EntriesHash != daymodel.EntriesHash(sc.Date, got.Entries) {
				t.Fatalf("entries_hash %q, want the digest of the entries", got.EntriesHash)
			}
			got.EntriesHash = "" // set by the builder, not part of the engine output
			if g, w := marshal(t, got), marshal(t, want); !bytes.Equal(g, w) {
				t.Fatalf("GET /api/days/%s differs from the engine on inputs.json (hash %s, want %s)", sc.Date, got.InputsHash, want.InputsHash)
			}
			// Every scenario, commits included (WP K): no exceptions left.
			golden, _ := sc.ExpectedJSON()
			var gm model.DayModel
			if err := json.Unmarshal(golden, &gm); err != nil {
				t.Fatal(err)
			}
			if g, w := marshal(t, got), marshal(t, gm); !bytes.Equal(g, w) {
				t.Fatal("GET /api/days differs from expected.json")
			}
			if calls := d.plugin.Calls(); len(calls) == 0 || calls[0] != "Render" {
				t.Fatalf("plugin calls %v, want a render first", calls)
			}
		})
	}
}

// TestDaemonLiveStreamAndErrors covers /api/live, the SSE bridge
// (day.changed and live.changed after an ingest) and the empty-slice
// responses. The time-zone problem is TestDaemonDayWithoutTimezone.
func TestDaemonLiveStreamAndErrors(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(root + "/single-repo")
	if err != nil {
		t.Fatal(err)
	}
	p := runtime.NewPaths(t.TempDir(), "")
	// Stage only the events; the spool records arrive while streaming.
	if err := scenario.StageEvents(context.Background(), sc, p); err != nil {
		t.Fatal(err)
	}
	// "Now" is inside the afternoon session's second turn (prompt 19:44, Stop 19:52).
	now := time.Date(2026, 11, 2, 19, 45, 0, 0, time.UTC)
	d := start(t, p, func() time.Time { return now })

	// An empty day: every array is [] (never null).
	code, body := d.raw("/api/days/2026-10-01")
	if code != 200 || bytes.Contains(body, []byte("null")) {
		t.Fatalf("empty day: %d %s", code, body)
	}
	code, body = d.raw("/api/live")
	if code != 200 || !bytes.Contains(body, []byte(`"sessions":[]`)) {
		t.Fatalf("empty live: %d %s", code, body)
	}

	// Open the stream, then drop the spool records in.
	req, _ := http.NewRequest(http.MethodGet, d.c.BaseURL()+"/api/stream", nil)
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	if err := d.wired.Hub.WaitSubscribers(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if err := scenario.StageSpool(sc, p); err != nil {
		t.Fatal(err)
	}
	if _, err := d.wired.Ingester.IngestOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	sr := bufio.NewReader(resp.Body)
	deadline := time.Now().Add(15 * time.Second)
	event := ""
	for !(seen["day.changed:"+sc.Date.String()] && seen["live.changed"]) {
		if time.Now().After(deadline) {
			t.Fatalf("stream events seen: %v", seen)
		}
		line, err := sr.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
		case strings.HasPrefix(line, "data: ") && event == "day.changed":
			var dc struct{ Date string }
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &dc)
			seen["day.changed:"+dc.Date] = true
		case strings.HasPrefix(line, "data: "):
			seen[event] = true
		}
	}

	var lm model.LiveModel
	if err := d.get("/api/live", &lm); err != nil {
		t.Fatal(err)
	}
	if len(lm.Sessions) != 1 || !strings.HasPrefix(lm.Sessions[0].SessionID, "377eaf84") {
		t.Fatalf("live sessions: %+v", lm)
	}
	if s := lm.Sessions[0]; s.LastHookEvent == "" || s.Cwd == "" || s.RepoName != "acme-api" || s.CurrentTurn == nil {
		t.Fatalf("live session %+v", s)
	}

	// Diagnostics for doctor.
	var diag compose.Diagnostics
	if err := d.get("/control/diagnostics", &diag); err != nil {
		t.Fatal(err)
	}
	if diag.Ingester == nil || diag.Ingester.Ingested == 0 {
		t.Fatalf("diagnostics %+v", diag)
	}
	// The Codex reader reports its counters, and under IsolateClaude reads
	// a scratch Codex home, never the developer's ~/.codex.
	for deadline := time.Now().Add(10 * time.Second); (diag.Codex == nil || diag.Codex.Passes == 0) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		if err := d.get("/control/diagnostics", &diag); err != nil {
			t.Fatal(err)
		}
	}
	if c := diag.Codex; c == nil || !c.Enabled || c.Passes == 0 || !strings.HasSuffix(c.Home, "codex-home-test") || c.HomeFound {
		t.Fatalf("codex diagnostics %+v", c)
	}
	// The Codex panel in Settings → Integrations: the same reader, and (IsolateClaude) a
	// codex CLI that does not exist, so no real codex runs.
	var ci system.CodexIntegration
	if err := d.get("/api/integrations/codex", &ci); err != nil {
		t.Fatal(err)
	}
	if !ci.Reader.Enabled || !ci.Reader.Running || !strings.HasSuffix(ci.Reader.Home, "codex-home-test") || ci.Reader.TestedCLIVersion == "" ||
		ci.MCP.State != "codex_not_found" || ci.MCP.CLI != "" {
		t.Fatalf("codex integration %+v", ci)
	}
}

// TestDaemonDayWithoutTimezone: with the timezone setting left at "system"
// on a host whose zone has no IANA name (Windows without TZ; the CI's
// windows leg), GET /api/days/{date} through the composed server is the 409
// problem asking for the setting. Where the system zone resolves (macOS,
// Linux) the same request is a 200 day. Not parallel: it clears TZ.
func TestDaemonDayWithoutTimezone(t *testing.T) {
	t.Setenv("TZ", "")
	_, zerr := engine.ResolveZone(model.TimezoneSystem)
	p := runtime.NewPaths(t.TempDir(), "")
	d := start(t, p, time.Now)
	code, body := d.raw("/api/days/2026-11-02")
	if !errors.Is(zerr, engine.ErrSystemZoneUnknown) {
		t.Logf("system zone resolves on this host (%v): checking the 200 branch", zerr)
		if code != http.StatusOK {
			t.Fatalf("system zone resolves (%v), but GET day: %d %s", zerr, code, body)
		}
		return
	}
	t.Log("system zone has no IANA name on this host: checking the 409 branch")
	var problem struct {
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &problem); err != nil || code != http.StatusConflict || problem.Status != http.StatusConflict ||
		!strings.Contains(problem.Detail, "Set the timezone setting") {
		t.Fatalf("GET day without a zone: %d %s (%v)", code, body, err)
	}
}

// TestSchemaNewerIsReturned: a database migrated by a newer binary makes
// Wire return store.ErrSchemaNewer (the CLI exits 0 on it).
func TestSchemaNewerIsReturned(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(context.Background(), p.DB, store.Options{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.WriteDB().Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (99999, 1)`); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	err = app.RunDaemon(context.Background(), app.DaemonOptions{Paths: p, Logger: slog.New(slog.DiscardHandler),
		Compose: compose.Options{Plugin: plugintest.NewFake(), IsolateClaude: true}.Wire})
	if !errors.Is(err, store.ErrSchemaNewer) {
		t.Fatalf("err %v", err)
	}
}

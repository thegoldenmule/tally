package compose_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// allEvents pages through GET /api/events.
func (d *daemon) allEvents() []events.Envelope {
	d.t.Helper()
	var out []events.Envelope
	after := int64(0)
	for {
		var page struct {
			Events       []events.Envelope `json:"events"`
			NextAfterSeq int64             `json:"next_after_seq"`
		}
		if err := d.get("/api/events?limit=1000&after_seq="+strconv.FormatInt(after, 10), &page); err != nil {
			d.t.Fatal(err)
		}
		out = append(out, page.Events...)
		if len(page.Events) == 0 || page.NextAfterSeq <= after {
			return out
		}
		after = page.NextAfterSeq
	}
}

// actorsOf maps each event type of source user in envs (after seq) to the
// actors it was appended with. The daemon's own events (a daily backup,
// source system) are left out.
func actorsOf(envs []events.Envelope, after int64) map[string][]events.Actor {
	m := map[string][]events.Actor{}
	for _, e := range envs {
		if e.Seq > after && e.Source == events.SourceUser {
			m[e.Type] = append(m[e.Type], e.Actor)
		}
	}
	return m
}

func lastSeq(envs []events.Envelope) int64 {
	if len(envs) == 0 {
		return 0
	}
	return envs[len(envs)-1].Seq
}

// cookie signs a browser in: a one-time code from POST /auth/code
// exchanged at GET /auth for the session cookie.
func (d *daemon) cookie() *http.Cookie {
	d.t.Helper()
	code, err := d.c.AuthCode(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Get(d.c.BaseURL() + code.Path)
	if err != nil {
		d.t.Fatal(err)
	}
	_ = resp.Body.Close()
	for _, c := range resp.Cookies() {
		return &http.Cookie{Name: c.Name, Value: c.Value}
	}
	d.t.Fatalf("no session cookie: %d", resp.StatusCode)
	return nil
}

// TestActorHeader is the MCP-PLAN.md §12.1 acceptance for the actor marker:
// with the bearer token, X-Tally-Actor: mcp makes an entry create, a rule
// create and an approve (and the project, settings, manual backup and repo
// writes: every user-command call site of MCP-PLAN.md §8) append events
// with actor mcp; the same header on a cookie request is ignored (actor
// user); an unknown value is a 400 that appends nothing; without the header
// the actor stays user.
func TestActorHeader(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	now := time.Date(2026, 11, 5, 18, 0, 0, 0, time.UTC)
	d := start(t, p, func() time.Time { return now })
	ctx := context.Background()

	// A fixed zone, so the days below are the same on every host.
	if err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"timezone": "America/Chicago"}, nil); err != nil {
		t.Fatal(err)
	}
	// A repository for patchRepo, as the scanner would discover it.
	root := "/Users/me/src/acme-api"
	repoID := model.RepoIDForRoot(root)
	rd, err := events.NewDraft(events.RepoStream(repoID), events.RepoDiscoveredV1{Root: root, Name: "acme-api"},
		events.Meta{OccurredAt: now, Source: events.SourceGit, Actor: events.ActorDaemon})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.wired.Store.Append(ctx, []events.Draft{rd}); err != nil {
		t.Fatal(err)
	}
	base := lastSeq(d.allEvents())

	mc, err := client.Connect(p)
	if err != nil {
		t.Fatal(err)
	}
	mc.SetHeader(client.HeaderActor, string(events.ActorMCP))

	var proj model.Project
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/projects", map[string]any{"code": "ACME", "name": "Acme"}, &proj); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/entries", map[string]any{
		"start": "2026-11-02T15:00:00Z", "end": "2026-11-02T16:00:00Z", "project_id": proj.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/rules", map[string]any{
		"priority": 0, "enabled": true, "match": map[string]any{"kind": "dir", "value": "/Users/me/notes"},
		"then": map[string]any{"project_id": proj.ID}}, nil); err != nil {
		t.Fatal(err)
	}
	var day model.DayModel
	if err := mc.Do(ctx, http.MethodGet, "/api/days/2026-11-02", &day); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/days/2026-11-02/approve", map[string]any{"entries_hash": day.EntriesHash}, nil); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"grid_minutes": 30}, nil); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/system/backup", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPatch, "/api/repos/"+repoID, map[string]any{"ignored": true}, nil); err != nil {
		t.Fatal(err)
	}
	// Archive and unarchive (CCR MCP-2), the pair behind MCP's archive_project.
	if err := mc.DoJSON(ctx, http.MethodDelete, "/api/projects/"+proj.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := mc.DoJSON(ctx, http.MethodPost, "/api/projects/"+proj.ID+"/unarchive", nil, nil); err != nil {
		t.Fatal(err)
	}
	all := d.allEvents()
	got := actorsOf(all, base)
	for _, typ := range []string{events.TypeProjectCreated, events.TypeEntryCreated, events.TypeRuleCreated, events.TypeDayApproved,
		events.TypeSettingsChanged, events.TypeSystemBackupCreated, events.TypeRepoUpdated,
		events.TypeProjectArchived, events.TypeProjectUnarchived} {
		if len(got[typ]) == 0 {
			t.Errorf("no %s event (have %v)", typ, got)
		}
		for _, a := range got[typ] {
			if a != events.ActorMCP {
				t.Errorf("%s actor %q, want mcp", typ, a)
			}
		}
	}
	for _, e := range all {
		if e.Seq > base && e.Source == events.SourceUser && e.Actor != events.ActorMCP {
			t.Errorf("user event %s (%s) has actor %q, want mcp", e.Type, e.ID, e.Actor)
		}
	}

	// An unknown actor is a 400 and appends nothing.
	base = lastSeq(all)
	bad, err := client.Connect(p)
	if err != nil {
		t.Fatal(err)
	}
	bad.SetHeader(client.HeaderActor, "foo")
	err = bad.DoJSON(ctx, http.MethodPost, "/api/entries", map[string]any{
		"start": "2026-11-03T15:00:00Z", "end": "2026-11-03T16:00:00Z"}, nil)
	var se *client.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadRequest {
		t.Fatalf("X-Tally-Actor: foo: %v, want 400", err)
	}
	if n := len(actorsOf(d.allEvents(), base)); n != 0 {
		t.Fatalf("a refused request appended %d event types", n)
	}

	// A cookie request may not claim an actor: the header is ignored.
	ck := d.cookie()
	body, _ := json.Marshal(map[string]any{"start": "2026-11-03T15:00:00Z", "end": "2026-11-03T16:00:00Z"})
	req, _ := http.NewRequest(http.MethodPost, d.c.BaseURL()+"/api/entries", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(client.HeaderActor, string(events.ActorMCP))
	req.AddCookie(ck)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("cookie create: %d", resp.StatusCode)
	}
	// The same cookie with an unknown value is not refused either.
	req, _ = http.NewRequest(http.MethodGet, d.c.BaseURL()+"/api/settings", nil)
	req.Header.Set(client.HeaderActor, "foo")
	req.AddCookie(ck)
	if resp, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cookie with X-Tally-Actor: foo: %d, want 200", resp.StatusCode)
	}
	// And a bearer request without the header is the user.
	if err := d.c.DoJSON(ctx, http.MethodPost, "/api/entries", map[string]any{
		"start": "2026-11-03T17:00:00Z", "end": "2026-11-03T18:00:00Z"}, nil); err != nil {
		t.Fatal(err)
	}
	got = actorsOf(d.allEvents(), base)
	if a := got[events.TypeEntryCreated]; len(a) != 2 || a[0] != events.ActorUser || a[1] != events.ActorUser {
		t.Fatalf("cookie and plain bearer entry.created actors %v, want [user user]", a)
	}
}

// TestMCPEnabledSetting: a fresh database reads mcp.enabled true; PUT
// {"mcp":{"enabled":false}} appends settings.changed(mcp.enabled, false)
// and GET reads it back; null resets it to the default.
func TestMCPEnabledSetting(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	d := start(t, p, time.Now)
	ctx := context.Background()

	_, raw := d.raw("/api/settings")
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["mcp"]) != `{"enabled":true}` {
		t.Fatalf("fresh settings mcp = %s, want {\"enabled\":true}", doc["mcp"])
	}

	base := lastSeq(d.allEvents())
	var s model.Settings
	if err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"mcp": map[string]any{"enabled": false}}, &s); err != nil {
		t.Fatal(err)
	}
	if s.MCP.Enabled {
		t.Fatal("PUT response still has mcp.enabled true")
	}
	var changed []events.SettingsChangedV1
	for _, e := range d.allEvents() {
		if e.Seq <= base || e.Type != events.TypeSettingsChanged {
			continue // the daemon's own events (a backup) may land meanwhile
		}
		var v events.SettingsChangedV1
		if err := json.Unmarshal(e.Data, &v); err != nil {
			t.Fatal(err)
		}
		changed = append(changed, v)
	}
	if len(changed) != 1 || changed[0].Key != "mcp.enabled" || string(changed[0].Value) != "false" {
		t.Fatalf("settings.changed %+v, want one mcp.enabled=false", changed)
	}
	s = model.Settings{}
	if err := d.get("/api/settings", &s); err != nil || s.MCP.Enabled {
		t.Fatalf("GET after PUT: %+v %v", s.MCP, err)
	}

	// A non-bool is a 422; null restores the default.
	err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"mcp": map[string]any{"enabled": "yes"}}, nil)
	var se *client.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnprocessableEntity {
		t.Fatalf("mcp.enabled \"yes\": %v, want 422", err)
	}
	if err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"mcp": map[string]any{"enabled": nil}}, &s); err != nil || !s.MCP.Enabled {
		t.Fatalf("reset: %+v %v", s.MCP, err)
	}
}

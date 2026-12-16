package system_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/gofrs/flock"

	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

type env struct {
	api   humatest.TestAPI
	db    *store.DB
	paths runtime.Paths
	fake  *plugintest.Fake
}

func newEnv(t *testing.T) *env {
	t.Helper()
	p := runtime.NewPaths(t.TempDir(), "")
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.Background(), p.DB, store.Options{Projections: reg, BackupDir: p.Backups})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	fake := plugintest.NewFake()
	fake.Path = p.ClaudeMarketplace
	_, api := humatest.New(t)
	system.Register(api, system.Deps{
		Plugin: fake, Store: db, Paths: p, Build: system.Build{Version: "1.2.3", Commit: "abc", Date: "today"},
		StartedAt: time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC),
		Settings:  func(ctx context.Context) (model.Settings, error) { return settings.Load(ctx, db.ReadDB(), "off") },
		Doctor: func(context.Context) (system.DoctorReport, error) {
			return system.DoctorReport{Version: "1.2.3", OK: true}, nil
		},
	})
	return &env{api: api, db: db, paths: p, fake: fake}
}

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v
}

func TestStubsWithoutDeps(t *testing.T) {
	_, api := humatest.New(t)
	system.Register(api, system.Deps{})
	for _, path := range []string{"/api/system", "/api/settings", "/api/events", "/api/integrations/claude", "/api/system/doctor"} {
		if resp := api.Get(path); resp.Code != http.StatusNotImplemented {
			t.Errorf("GET %s: %d", path, resp.Code)
		}
	}
}

func TestWeeklyGoal(t *testing.T) {
	e := newEnv(t)
	get := func() float64 {
		return decode[model.Settings](t, e.api.Get("/api/settings").Body.Bytes()).WeeklyGoalHours
	}
	if get() != 40 {
		t.Fatal("expected a 40-hour default")
	}
	for _, tc := range []struct {
		value any
		code  int
		want  float64
	}{{37.5, 200, 37.5}, {0, 422, 37.5}, {169, 422, 37.5}, {nil, 200, 40}} {
		res := e.api.Put("/api/settings", map[string]any{"weekly_goal_hours": tc.value})
		if res.Code != tc.code || get() != tc.want {
			t.Fatalf("patch %v: %d %s", tc.value, res.Code, res.Body)
		}
	}
}

func TestPreferClientSetting(t *testing.T) {
	e := newEnv(t)
	get := func() bool {
		return decode[model.Settings](t, e.api.Get("/api/settings").Body.Bytes()).Conflicts.PreferClient
	}
	if !get() {
		t.Fatal("expected client precedence by default")
	}
	for _, value := range []any{false, nil} {
		res := e.api.Put("/api/settings", map[string]any{"conflicts": map[string]any{"prefer_client": value}})
		if res.Code != 200 || get() != (value == nil) {
			t.Fatalf("patch %v: %d %s", value, res.Code, res.Body)
		}
	}
}

func TestSettingsGetPutValidation(t *testing.T) {
	e := newEnv(t)
	resp := e.api.Get("/api/settings")
	if resp.Code != 200 {
		t.Fatalf("get: %d %s", resp.Code, resp.Body)
	}
	cur := decode[model.Settings](t, resp.Body.Bytes())
	if def := model.DefaultSettings("off"); cur.GridMinutes != def.GridMinutes || cur.Backups != def.Backups {
		t.Fatalf("defaults: %+v", cur)
	}

	// No change appends nothing.
	before, _ := e.db.MaxSeq(context.Background())
	if resp := e.api.Put("/api/settings", cur); resp.Code != 200 {
		t.Fatalf("put same: %d %s", resp.Code, resp.Body)
	}
	if after, _ := e.db.MaxSeq(context.Background()); after != before {
		t.Fatalf("unchanged PUT appended %d events", after-before)
	}

	// Two changed keys: two settings.changed events with one correlation id.
	next := cur
	next.GridMinutes = 30
	next.Backups.DailyKeep = 14
	resp = e.api.Put("/api/settings", next)
	if resp.Code != 200 {
		t.Fatalf("put: %d %s", resp.Code, resp.Body)
	}
	got := decode[model.Settings](t, resp.Body.Bytes())
	if got.GridMinutes != 30 || got.Backups.DailyKeep != 14 {
		t.Fatalf("returned %+v", got)
	}
	evs, _ := e.db.ReadAfter(context.Background(), before, 10)
	if len(evs) != 2 || evs[0].Type != events.TypeSettingsChanged || evs[0].CorrelationID == "" || evs[0].CorrelationID != evs[1].CorrelationID {
		t.Fatalf("events %+v", evs)
	}
	keys := []string{}
	for _, ev := range evs {
		var c events.SettingsChangedV1
		_ = json.Unmarshal(ev.Data, &c)
		keys = append(keys, c.Key)
	}
	if strings.Join(keys, ",") != "grid_minutes,backups.daily_keep" {
		t.Fatalf("keys %v", keys)
	}
	if evs[0].Actor != events.ActorUser || evs[0].Source != events.SourceUser {
		t.Fatalf("attribution %+v", evs[0])
	}

	// Every problem is reported at once, and nothing is stored.
	bad := next
	bad.TicketRegex = "("
	bad.Timezone = "Mars/Base"
	bad.Update.Source = "ftp://example.com"
	bad.WorkHours.Mon = []model.ClockRange{{Start: "18:00", End: "08:00"}}
	n, _ := e.db.MaxSeq(context.Background())
	resp = e.api.Put("/api/settings", bad)
	if resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid: %d %s", resp.Code, resp.Body)
	}
	for _, k := range []string{"ticket_regex", "timezone", "update.source", "work_hours"} {
		if !strings.Contains(resp.Body.String(), k) {
			t.Errorf("422 does not mention %s: %s", k, resp.Body)
		}
	}
	if m, _ := e.db.MaxSeq(context.Background()); m != n {
		t.Fatal("invalid PUT stored something")
	}
}

// A stored null means "use the default" (settings.LoadReport); the API
// reports the default and a PUT of it appends nothing.
func TestSettingsStoredNullIsDefault(t *testing.T) {
	e := newEnv(t)
	d, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "grid_minutes", Value: json.RawMessage(`30`)},
		events.Meta{Source: events.SourceUser, Actor: events.ActorUser})
	n, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "grid_minutes", Value: json.RawMessage(`null`)},
		events.Meta{Source: events.SourceUser, Actor: events.ActorUser})
	for _, dr := range []events.Draft{d, n} {
		if _, err := e.db.Append(context.Background(), []events.Draft{dr}); err != nil {
			t.Fatal(err)
		}
	}
	resp := e.api.Get("/api/settings")
	if got := decode[model.Settings](t, resp.Body.Bytes()); got.GridMinutes != 15 {
		t.Fatalf("grid_minutes = %d, want the default 15", got.GridMinutes)
	}
}

func TestEventsPaging(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		d, _ := events.NewDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: "v"}, events.Meta{Source: events.SourceSystem, Actor: events.ActorDaemon})
		if _, err := e.db.Append(context.Background(), []events.Draft{d}); err != nil {
			t.Fatal(err)
		}
	}
	page := decode[system.EventsPage](t, e.api.Get("/api/events?limit=2").Body.Bytes())
	if len(page.Events) != 2 || page.NextAfterSeq != page.Events[1].Seq {
		t.Fatalf("page 1 %+v", page)
	}
	seen := len(page.Events)
	for i := 0; i < 10 && len(page.Events) > 0; i++ {
		page = decode[system.EventsPage](t, e.api.Get("/api/events?limit=2&after_seq="+itoa(page.NextAfterSeq)).Body.Bytes())
		seen += len(page.Events)
	}
	max, _ := e.db.MaxSeq(context.Background())
	if int64(seen) != max {
		t.Fatalf("paged %d events, log has %d", seen, max)
	}
	empty := decode[system.EventsPage](t, e.api.Get("/api/events?after_seq="+itoa(max)).Body.Bytes())
	if len(empty.Events) != 0 || empty.NextAfterSeq != max {
		t.Fatalf("empty page %+v", empty)
	}
	if !strings.Contains(e.api.Get("/api/events?after_seq="+itoa(max)).Body.String(), `"events":[]`) {
		t.Fatal("events must be [] not null")
	}
	if resp := e.api.Get("/api/events?limit=5000"); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("limit over max: %d", resp.Code)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestIntegrationActionsWithFake(t *testing.T) {
	e := newEnv(t)
	status := func() system.ClaudeIntegration {
		return decode[system.ClaudeIntegration](t, e.api.Get("/api/integrations/claude").Body.Bytes())
	}
	if s := status(); s.Health != wantBroken || len(s.ManualCommands.Install) != 2 {
		t.Fatalf("fresh %+v", s)
	}
	if resp := e.api.Post("/api/integrations/claude/install"); resp.Code != 200 {
		t.Fatalf("install: %d %s", resp.Code, resp.Body)
	} else if s := decode[system.ClaudeIntegration](t, resp.Body.Bytes()); !s.Plugin.Installed {
		t.Fatalf("after install %+v", s)
	}
	if resp := e.api.Post("/api/integrations/claude/repair"); resp.Code != 200 {
		t.Fatalf("repair: %d %s", resp.Code, resp.Body)
	}
	if resp := e.api.Post("/api/integrations/claude/uninstall"); resp.Code != 200 {
		t.Fatalf("uninstall: %d %s", resp.Code, resp.Body)
	} else if s := decode[system.ClaudeIntegration](t, resp.Body.Bytes()); s.Plugin.Installed {
		t.Fatalf("after uninstall %+v", s)
	}

	// No claude CLI: 424 with the manual commands.
	e.fake.CLIFound = false
	resp := e.api.Post("/api/integrations/claude/install")
	if resp.Code != http.StatusFailedDependency || !strings.Contains(resp.Body.String(), "claude plugin install tally@tally-local") ||
		!strings.Contains(resp.Body.String(), `"code":"claude_cli_missing"`) {
		t.Fatalf("no CLI: %d %s", resp.Code, resp.Body)
	}
}

const wantBroken = "broken"

func TestRetentionNeedsConfirmation(t *testing.T) {
	e := newEnv(t)
	resp := e.api.Post("/api/integrations/claude/retention", map[string]any{"cleanup_period_days": 365, "confirm": false})
	if resp.Code != http.StatusUnprocessableEntity || e.fake.Retention() != 0 {
		t.Fatalf("unconfirmed: %d %s (retention %d)", resp.Code, resp.Body, e.fake.Retention())
	}
	resp = e.api.Post("/api/integrations/claude/retention", map[string]any{"cleanup_period_days": 365, "confirm": true})
	if resp.Code != 200 || e.fake.Retention() != 365 {
		t.Fatalf("confirmed: %d %s (retention %d)", resp.Code, resp.Body, e.fake.Retention())
	}
	if s := decode[system.ClaudeIntegration](t, resp.Body.Bytes()); s.Transcripts.CleanupPeriodDays != 365 {
		t.Fatalf("status %+v", s.Transcripts)
	}
	if resp := e.api.Post("/api/integrations/claude/retention", map[string]any{"cleanup_period_days": 0, "confirm": true}); resp.Code/100 != 4 {
		t.Fatalf("zero days: %d", resp.Code)
	}
	// Only raising is allowed: equal and lower values are refused, with a reason.
	for _, days := range []int{365, 100} {
		resp := e.api.Post("/api/integrations/claude/retention", map[string]any{"cleanup_period_days": days, "confirm": true})
		if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "can only be raised") || e.fake.Retention() != 365 {
			t.Fatalf("%d days: %d %s", days, resp.Code, resp.Body)
		}
	}
	if resp := e.api.Post("/api/integrations/claude/retention", map[string]any{"cleanup_period_days": 400, "confirm": true}); resp.Code != 200 || e.fake.Retention() != 400 {
		t.Fatalf("raise: %d %s", resp.Code, resp.Body)
	}
}

func TestSystemInfoBackupAndRebuild(t *testing.T) {
	e := newEnv(t)
	d, _ := events.NewDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: "v"}, events.Meta{Source: events.SourceSystem, Actor: events.ActorDaemon})
	_, _ = e.db.Append(context.Background(), []events.Draft{d})
	if err := os.WriteFile(filepath.Join(e.paths.SpoolIncoming, "a.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.paths.Backups, "daily-2026-11-01.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	info := decode[system.SystemInfo](t, e.api.Get("/api/system").Body.Bytes())
	if info.Version != "1.2.3" || info.DataDir != e.paths.DataDir || info.DBSizeBytes <= 0 || info.SchemaVersion < 1 ||
		info.EventCount < 1 || info.SpoolBacklog != 1 || info.Quarantined != 0 || info.OS == "" {
		t.Fatalf("info %+v", info)
	}
	if len(info.Backups) == 0 {
		t.Fatalf("backups %+v", info.Backups)
	}

	resp := e.api.Post("/api/system/backup")
	if resp.Code != http.StatusCreated {
		t.Fatalf("backup: %d %s", resp.Code, resp.Body)
	}
	b := decode[system.BackupInfo](t, resp.Body.Bytes())
	if b.Reason != "manual" || b.SizeBytes <= 0 || filepath.Dir(b.Path) != e.paths.Backups {
		t.Fatalf("backup %+v", b)
	}
	info = decode[system.SystemInfo](t, e.api.Get("/api/system").Body.Bytes())
	found := false
	for _, bi := range info.Backups {
		found = found || (bi.Path == b.Path && bi.Reason == "manual")
	}
	if !found {
		t.Fatalf("manual backup not listed: %+v", info.Backups)
	}
	reasons := map[string]bool{}
	for _, bi := range info.Backups {
		reasons[bi.Reason] = true
	}
	if !reasons["daily"] || !reasons["manual"] {
		t.Fatalf("reasons %v", reasons)
	}

	resp = e.api.Post("/api/system/rebuild", map[string]any{"projection": "settings"})
	if resp.Code != 200 {
		t.Fatalf("rebuild: %d %s", resp.Code, resp.Body)
	}
	if r := decode[system.RebuildResult](t, resp.Body.Bytes()); len(r.Projections) != 1 || r.Projections[0] != "settings" || r.Events < 1 {
		t.Fatalf("rebuild %+v", r)
	}
	if resp := e.api.Post("/api/system/rebuild", map[string]any{"projection": "nope"}); resp.Code != http.StatusNotFound {
		t.Fatalf("unknown projection: %d %s", resp.Code, resp.Body)
	}
	if resp := e.api.Post("/api/system/rebuild"); resp.Code != 200 {
		t.Fatalf("rebuild all: %d %s", resp.Code, resp.Body)
	}
}

func TestPurge(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, k := range []store.BlobKind{store.BlobPrompt, store.BlobCommand} {
		if _, err := e.db.PutBlob(ctx, k, []byte("secret text"), old); err != nil {
			t.Fatal(err)
		}
	}
	// Retention default 90 days: both old blobs go; kind filter first.
	resp := e.api.Post("/api/system/purge", map[string]any{"kind": "prompt", "before": "2021-01-01T00:00:00Z"})
	if resp.Code != 200 {
		t.Fatalf("purge: %d %s", resp.Code, resp.Body)
	}
	if r := decode[system.PurgeResult](t, resp.Body.Bytes()); r.Deleted != 1 || r.Bytes != int64(len("secret text")) {
		t.Fatalf("result %+v", r)
	}
	if r := decode[system.PurgeResult](t, e.api.Post("/api/system/purge", map[string]any{"before": "2021-01-01T00:00:00Z"}).Body.Bytes()); r.Deleted != 1 {
		t.Fatalf("all-kinds purge %+v", r)
	}
	if resp := e.api.Post("/api/system/purge", map[string]any{"kind": "prompt"}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("purge without before: %d %s", resp.Code, resp.Body)
	}
	if resp := e.api.Post("/api/system/purge", map[string]any{"before": "2021-01-01"}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a date is not an instant: %d", resp.Code)
	}
	if resp := e.api.Post("/api/system/purge", map[string]any{"kind": "secrets", "before": "2021-01-01T00:00:00Z"}); resp.Code/100 != 4 {
		t.Fatalf("unknown kind accepted: %d", resp.Code)
	}
}

// The redacted hook payload still holds free text: it is a purge kind,
// and an all-kinds purge takes it too.
func TestPurgeHookPayload(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for range 2 {
		if _, err := e.db.PutBlob(ctx, store.BlobHookPayload, []byte(`{"tool_input":{"description":"secret"}}`), old); err != nil {
			t.Fatal(err)
		}
	}
	resp := e.api.Post("/api/system/purge", map[string]any{"kind": "hook_payload", "before": "2021-01-01T00:00:00Z"})
	if r := decode[system.PurgeResult](t, resp.Body.Bytes()); resp.Code != 200 || r.Deleted != 2 {
		t.Fatalf("hook_payload purge: %d %s", resp.Code, resp.Body)
	}
	if _, err := e.db.PutBlob(ctx, store.BlobHookPayload, []byte(`{}`), old); err != nil {
		t.Fatal(err)
	}
	if r := decode[system.PurgeResult](t, e.api.Post("/api/system/purge", map[string]any{"before": "2021-01-01T00:00:00Z"}).Body.Bytes()); r.Deleted != 1 {
		t.Fatalf("all-kinds purge kept the hook payload: %+v", r)
	}
}

// The kind enum of the purge API is exactly store.TextBlobKinds.
func TestPurgeKindEnum(t *testing.T) {
	f, ok := reflect.TypeFor[system.PurgeBody]().FieldByName("Kind")
	if !ok {
		t.Fatal("no Kind field")
	}
	var want []string
	for _, k := range store.TextBlobKinds {
		want = append(want, string(k))
	}
	if got := f.Tag.Get("enum"); got != strings.Join(want, ",") {
		t.Fatalf("enum %q, want %q", got, strings.Join(want, ","))
	}
}

// A purge in the future is refused; a purge is recorded for the System
// page, and it deletes the rollback artifacts from before its cutoff.
func TestPurgeBoundsAndAudit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if resp := e.api.Post("/api/system/purge", map[string]any{"before": now.Add(time.Hour).Format(time.RFC3339)}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("future before: %d %s", resp.Code, resp.Body)
	}
	if rec, _ := e.db.LastPurge(); rec != nil {
		t.Fatalf("refused purge recorded %+v", rec)
	}
	if strings.Contains(e.api.Get("/api/system").Body.String(), "last_purge") {
		t.Fatal("last_purge before any purge")
	}
	old := now.AddDate(0, 0, -30)
	if _, err := e.db.PutBlob(ctx, store.BlobPrompt, []byte("secret text"), old); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(e.paths.Backups, "rollback-"+old.Format("20060102T150405Z")+".blobs.jsonl")
	fresh := filepath.Join(e.paths.Backups, "rollback-"+now.Format("20060102T150405Z")+".blobs.jsonl")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte(`{"bytes":"secret text"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	// A client clock slightly ahead of the daemon's is fine.
	resp := e.api.Post("/api/system/purge", map[string]any{"before": now.Add(20 * time.Second).Format(time.RFC3339)})
	r := decode[system.PurgeResult](t, resp.Body.Bytes())
	if resp.Code != 200 || r.Deleted != 1 || r.Artifacts != 1 {
		t.Fatalf("purge: %d %s", resp.Code, resp.Body)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("old rollback export kept: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("a rollback export of the last hour was deleted: %v", err)
	}
	info := decode[system.SystemInfo](t, e.api.Get("/api/system").Body.Bytes())
	lp := info.LastPurge
	if lp == nil || lp.Trigger != store.PurgeUser || lp.Deleted != 1 || lp.Artifacts != 1 || len(lp.Kinds) != len(store.TextBlobKinds) || lp.Cutoff.After(time.Now()) {
		t.Fatalf("last purge %+v", lp)
	}
}

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	resp := e.api.Get("/api/system/doctor")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"results":[]`) {
		t.Fatalf("doctor: %d %s", resp.Code, resp.Body)
	}
}

func TestSettingsPartialAndNullReset(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	get := func() model.Settings {
		return decode[model.Settings](t, e.api.Get("/api/settings").Body.Bytes())
	}
	// Only the keys present change; nested keys nest; one event each.
	before, _ := e.db.MaxSeq(ctx)
	resp := e.api.Put("/api/settings", map[string]any{"grid_minutes": 30, "update": map[string]any{"channel": "beta"}})
	if resp.Code != 200 {
		t.Fatalf("partial: %d %s", resp.Code, resp.Body)
	}
	if s := get(); s.GridMinutes != 30 || s.Update.Channel != model.ChannelBeta || s.LeadIn != model.DefaultSettings("off").LeadIn {
		t.Fatalf("after partial %+v", s)
	}
	if evs, _ := e.db.ReadAfter(ctx, before, 10); len(evs) != 2 {
		t.Fatalf("events %d", len(evs))
	}
	// An unchanged key appends nothing.
	n, _ := e.db.MaxSeq(ctx)
	if resp := e.api.Put("/api/settings", map[string]any{"grid_minutes": 30}); resp.Code != 200 {
		t.Fatalf("same: %d", resp.Code)
	}
	if m, _ := e.db.MaxSeq(ctx); m != n {
		t.Fatal("an unchanged key appended an event")
	}
	// null resets to the default and stores a null.
	resp = e.api.Put("/api/settings", map[string]any{"grid_minutes": nil, "update": map[string]any{"channel": nil}})
	if resp.Code != 200 {
		t.Fatalf("reset: %d %s", resp.Code, resp.Body)
	}
	if s := get(); s.GridMinutes != 15 || s.Update.Channel != model.ChannelStable {
		t.Fatalf("after reset %+v", s)
	}
	evs, _ := e.db.ReadAfter(ctx, n, 10)
	if len(evs) != 2 || !strings.Contains(string(evs[0].Data), `"value":null`) {
		t.Fatalf("reset events %+v", evs)
	}
	// Resetting what is already the default appends nothing.
	n, _ = e.db.MaxSeq(ctx)
	if resp := e.api.Put("/api/settings", map[string]any{"grid_minutes": nil}); resp.Code != 200 {
		t.Fatalf("reset again: %d", resp.Code)
	}
	if m, _ := e.db.MaxSeq(ctx); m != n {
		t.Fatal("resetting a default appended an event")
	}
	// Work hours merge by weekday.
	if resp := e.api.Put("/api/settings", map[string]any{"work_hours": map[string]any{"sat": []map[string]string{{"start": "10:00", "end": "12:00"}}}}); resp.Code != 200 {
		t.Fatalf("hours: %d %s", resp.Code, resp.Body)
	}
	if s := get(); len(s.WorkHours.Sat) != 1 || len(s.WorkHours.Mon) != 1 {
		t.Fatalf("work hours %+v", s.WorkHours)
	}
	// Unknown keys, wrong types and invalid values are 422 and store nothing.
	n, _ = e.db.MaxSeq(ctx)
	for _, body := range []map[string]any{
		{"nonsense": 1},
		{"update": map[string]any{"nonsense": 1}},
		{"grid_minutes": "fast"},
		{"lead_in": "11m"},
		{"grid_minutes": 45, "lead_in": "2m"},
	} {
		if resp := e.api.Put("/api/settings", body); resp.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d %s", body, resp.Code, resp.Body)
		}
	}
	if m, _ := e.db.MaxSeq(ctx); m != n {
		t.Fatal("a rejected patch stored something")
	}
}

// A CLI action holding the plugin lock makes a UI action a 409, and the status
// names the single Claude profile the daemon follows.
func TestPluginLockAndProfileAdvice(t *testing.T) {
	e := newEnv(t)
	fl := flock.New(system.PluginLockPath(e.paths.DataDir))
	if ok, err := fl.TryLock(); err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if resp := e.api.Post("/api/integrations/claude/install"); resp.Code != http.StatusConflict {
		t.Fatalf("install while the CLI holds the lock: %d %s", resp.Code, resp.Body)
	}
	_ = fl.Unlock()
	if resp := e.api.Post("/api/integrations/claude/install"); resp.Code != 200 {
		t.Fatalf("install after unlock: %d", resp.Code)
	}
	// A short hold (the daemon's re-render after an MCP toggle) is waited
	// out, not refused.
	if ok, err := fl.TryLock(); err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	time.AfterFunc(300*time.Millisecond, func() { _ = fl.Unlock() })
	if resp := e.api.Post("/api/integrations/claude/repair"); resp.Code != 200 {
		t.Fatalf("repair during a short hold: %d %s", resp.Code, resp.Body)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/profiles/work")
	if body := e.api.Get("/api/integrations/claude").Body.String(); !strings.Contains(body, "one Claude profile") || !strings.Contains(body, "/profiles/work") {
		t.Fatalf("advice lacks the profile note: %s", body)
	}
}

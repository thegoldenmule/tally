package perf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	catcmd "github.com/thegoldenmule/tally/internal/commands/catalog"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

// PLAN.md §15.3 Phase 5 item 5 targets.
const (
	dayTarget     = 150 * time.Millisecond // GET /api/days/{date} p95
	weekTarget    = 500 * time.Millisecond // GET /api/weeks/{isoWeek}
	rebuildTarget = 60 * time.Second       // full rebuild
	ingestTarget  = 2000.0                 // spool → store, events/s
)

// TestYear is the Phase 5 performance run (`task perf`). It needs
// TALLY_PERF=1; it generates (or reuses, with TALLY_PERF_DIR) a synthetic
// year, then measures day and week loads over HTTP (cold and warm),
// a full rebuild, spool ingest throughput and the process RSS, prints a
// results table and fails on any missed target. TALLY_PERF_DAYS shortens
// the year; TALLY_PERF_PROFILE=<dir> writes CPU and heap profiles;
// TALLY_PERF_ONLY=daemon,day,week,memory,rebuild,ingest runs only those parts.
func TestYear(t *testing.T) {
	if os.Getenv("TALLY_PERF") != "1" {
		t.Skip("performance run: set TALLY_PERF=1 (task perf)")
	}
	ctx := context.Background()
	dir := os.Getenv("TALLY_PERF_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	opts := Options{}
	if s := os.Getenv("TALLY_PERF_DAYS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatal(err)
		}
		opts.Days = n
	}
	profDir := os.Getenv("TALLY_PERF_PROFILE")
	only := func(part string) bool {
		o := os.Getenv("TALLY_PERF_ONLY")
		return o == "" || slices.Contains(strings.Split(o, ","), part)
	}
	res := &results{}
	rep := ensureYear(t, dir, opts, res)
	dbPath := filepath.Join(dir, "tally.db")
	if fi, err := os.Stat(dbPath); err == nil {
		res.note("database", fmt.Sprintf("%d events, %.0f MB (%s, %d days from %s)", rep.Events, float64(fi.Size())/1e6, rep.Zone, rep.Days, rep.From))
	}
	res.note("days", fmt.Sprintf("busiest %s (%d hook events), mid-year %s (%d hook events)",
		rep.Busiest, rep.HookEvents[rep.Busiest], rep.Mid, rep.HookEvents[rep.Mid]))

	open := func() *store.DB {
		reg, err := projectors.Registry()
		if err != nil {
			t.Fatal(err)
		}
		d, err := store.Open(ctx, dbPath, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	// The composed daemon first, so its RSS is not inflated by the rest.
	if only("daemon") {
		d := open()
		var ds []model.LocalDate
		for i := -3; i <= 3; i++ {
			ds = append(ds, rep.Mid.AddDays(i), rep.Busiest.AddDays(i))
		}
		daemonRSS(t, d, ds, res)
		_ = d.Close()
	}

	// Day loads. Cold: a freshly opened store (empty SQLite page cache)
	// and builder (empty DayModel cache), the first request after a daemon
	// start; the OS file cache stays warm. Warm, uncached: the open store
	// with a new builder per request, so every request reads the
	// projections and runs the engine. Warm, cached: the same builder,
	// inputs unchanged, so the engine result comes from the cache.
	for _, c := range []struct {
		name string
		date model.LocalDate
	}{{"mid-year", rep.Mid}, {"busiest", rep.Busiest}} {
		if !only("day") {
			break
		}
		path := "/api/days/" + c.date.String()
		var cold []time.Duration
		for i := 0; i < 10; i++ {
			d := open()
			srv := newServer(d)
			cold = append(cold, get(t, srv.URL+path))
			srv.Close()
			_ = d.Close()
		}
		res.timing("GET day "+c.name+" "+c.date.String()+", cold", cold, dayTarget)

		d := open()
		var warm []time.Duration
		stop := profile(t, profDir, "day-"+c.name)
		for i := 0; i < 30; i++ {
			srv := newServer(d)
			warm = append(warm, get(t, srv.URL+path))
			srv.Close()
		}
		stop()
		res.timing("GET day "+c.name+", warm (engine runs)", warm, dayTarget)
		srv := newServer(d)
		var cached []time.Duration
		for i := 0; i < 30; i++ {
			cached = append(cached, get(t, srv.URL+path))
		}
		srv.Close()
		res.timing("GET day "+c.name+", warm (engine cached)", cached, dayTarget)
		_ = d.Close()
	}

	// Week loads: the week of each day.
	for _, c := range []struct {
		name string
		date model.LocalDate
	}{{"mid-year", rep.Mid}, {"busiest", rep.Busiest}} {
		if !only("week") {
			break
		}
		path := "/api/weeks/" + c.date.ISOWeekOf().String()
		var cold []time.Duration
		for i := 0; i < 5; i++ {
			d := open()
			srv := newServer(d)
			cold = append(cold, get(t, srv.URL+path))
			srv.Close()
			_ = d.Close()
		}
		res.timing("GET week "+c.name+" "+c.date.ISOWeekOf().String()+", cold", cold, weekTarget)
		d := open()
		var warm []time.Duration
		for i := 0; i < 10; i++ {
			srv := newServer(d)
			warm = append(warm, get(t, srv.URL+path))
			srv.Close()
		}
		res.timing("GET week "+c.name+", warm (engine runs)", warm, weekTarget)
		_ = d.Close()
	}

	// RSS of this process with the year open and every day above served.
	if only("memory") {
		d := open()
		srv := newServer(d)
		for i := 0; i < 7; i++ {
			get(t, srv.URL+"/api/days/"+rep.Mid.AddDays(i-3).String())
		}
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		res.note("memory", fmt.Sprintf("RSS %s, Go heap in use %.0f MB, Go sys %.0f MB (test process, store open, days served)",
			rss(), float64(ms.HeapInuse)/1e6, float64(ms.Sys)/1e6))
		srv.Close()
		_ = d.Close()
	}

	// Full rebuild of every projection.
	if only("rebuild") {
		d := open()
		stop := profile(t, profDir, "rebuild")
		start := time.Now()
		done, err := d.Rebuild(ctx)
		el := time.Since(start)
		stop()
		if err != nil {
			t.Fatal(err)
		}
		res.single(fmt.Sprintf("rebuild (%d projections, %d events)", len(done), rep.Events), el, rebuildTarget,
			fmt.Sprintf("%.0f events/s", float64(rep.Events)/el.Seconds()))
		_ = d.Close()
	}

	// Ingest: spool records after the year through the real ingester, on
	// a copy of the year database.
	if only("ingest") {
		const n = 20000
		work := t.TempDir()
		d := open()
		cp := filepath.Join(work, "tally.db")
		if err := d.Backup(ctx, cp); err != nil {
			t.Fatal(err)
		}
		_ = d.Close()
		reg, err := projectors.Registry()
		if err != nil {
			t.Fatal(err)
		}
		dc, err := store.Open(ctx, cp, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		defer dc.Close()
		g, err := New(Options{Seed: rep.Seed, From: rep.From, Days: rep.Days, Zone: rep.Zone})
		if err != nil {
			t.Fatal(err)
		}
		sp := filepath.Join(work, "spool")
		for _, rec := range g.SpoolRecords(n) {
			if _, err := spool.Write(sp, rec); err != nil {
				t.Fatal(err)
			}
		}
		ing := claude.New(claude.Options{Store: dc, Spool: sp, Settle: -1, Logger: slog.New(slog.DiscardHandler),
			GitInfo: func(context.Context, string) claude.GitInfo { return claude.GitInfo{} }})
		stop := profile(t, profDir, "ingest")
		start := time.Now()
		st, err := ing.IngestOnce(ctx)
		el := time.Since(start)
		stop()
		if err != nil {
			t.Fatal(err)
		}
		if st.Ingested != n {
			t.Fatalf("ingested %d of %d: %+v", st.Ingested, n, st)
		}
		rate := float64(n) / el.Seconds()
		res.rate(fmt.Sprintf("ingest %d spool records → store (batch %d)", n, claude.DefaultBatchSize), el, rate, ingestTarget)
	}

	if profDir != "" {
		f, err := os.Create(filepath.Join(profDir, "heap.pprof"))
		if err == nil {
			_ = pprof.WriteHeapProfile(f)
			_ = f.Close()
		}
	}
	res.print(t)
}

// ensureYear generates the year into dir, or reuses it when dir holds one
// generated with the same options (ReportFile, also written by `tally dev
// gen-year`). A tally.db without a matching marker is never deleted: the
// run stops and asks for it to be removed by hand.
func ensureYear(t *testing.T, dir string, opts Options, res *results) Report {
	t.Helper()
	g, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	o := g.Options()
	repPath, dbPath := filepath.Join(dir, ReportFile), filepath.Join(dir, "tally.db")
	_, dbErr := os.Stat(dbPath)
	if b, err := os.ReadFile(repPath); err == nil && dbErr == nil {
		var rep Report
		if json.Unmarshal(b, &rep) == nil && rep.Seed == o.Seed && rep.Days == o.Days && rep.From == o.From && rep.Zone == o.Zone {
			res.note("generate", "reused "+dbPath)
			return rep
		}
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(dbPath + suffix); err == nil {
			t.Fatalf("%s exists but %s does not describe a year generated with these options (seed %d, %d days from %s, %s); "+
				"it is left alone: remove it (and %s) by hand, or point TALLY_PERF_DIR at an empty directory", dbPath+suffix, repPath,
				o.Seed, o.Days, o.From, o.Zone, ReportFile)
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d, err := store.Open(ctx, dbPath, g.StoreOptions(store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)}))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	rep, err := g.Run(ctx, d)
	el := time.Since(start)
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	res.note("generate", fmt.Sprintf("%d events in %s (%.0f events/s through store.Command, batch %d, projectors applied)",
		rep.Events, el.Round(time.Millisecond), float64(rep.Events)/el.Seconds(), o.BatchSize))
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return rep
}

// newServer serves the day and week endpoints as the daemon wires them:
// a daymodel.Builder on the read pool (a new one, so its cache is empty).
func newServer(d *store.DB) *httptest.Server {
	b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff}
	mux := http.NewServeMux()
	api.New(mux, api.Deps{
		Days:    days.Deps{Model: b},
		Catalog: catalog.Deps{Service: &catcmd.Service{Store: d, DB: d.ReadDB(), Builder: b}},
	})
	return httptest.NewServer(mux)
}

// get times one GET of url, body read included; it fails on a non-200.
func get(t *testing.T, url string) time.Duration {
	t.Helper()
	start := time.Now()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	el := time.Since(start)
	if err != nil || resp.StatusCode != http.StatusOK || n == 0 {
		t.Fatalf("GET %s: %d (%d bytes, %v)", url, resp.StatusCode, n, err)
	}
	return el
}

// profile starts a CPU profile named name in dir ("" = none) and returns
// its stop function.
func profile(t *testing.T, dir, name string) func() {
	if dir == "" {
		return func() {}
	}
	f, err := os.Create(filepath.Join(dir, name+".cpu.pprof"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		t.Fatal(err)
	}
	return func() {
		pprof.StopCPUProfile()
		_ = f.Close()
	}
}

// results collects the table rows.
type results struct {
	rows  [][5]string // measurement, result, target, pass, detail
	notes []string
	fail  []string
}

func (r *results) note(k, v string) { r.notes = append(r.notes, k+": "+v) }

func (r *results) add(name, got, target string, ok bool, detail string) {
	pass := "yes"
	if !ok {
		pass = "NO"
		r.fail = append(r.fail, name)
	}
	r.rows = append(r.rows, [5]string{name, got, target, pass, detail})
}

func (r *results) timing(name string, ds []time.Duration, target time.Duration) {
	s := slices.Clone(ds)
	slices.Sort(s)
	p := func(q float64) time.Duration { return s[min(len(s)-1, int(q*float64(len(s))))] }
	p95 := p(0.95)
	r.add(name, "p95 "+ms(p95), "p95 ≤ "+ms(target), p95 <= target,
		fmt.Sprintf("n=%d p50 %s max %s", len(s), ms(p(0.5)), ms(s[len(s)-1])))
}

func (r *results) single(name string, d, target time.Duration, detail string) {
	r.add(name, ms(d), "≤ "+ms(target), d <= target, detail)
}

func (r *results) rate(name string, d time.Duration, rate, target float64) {
	r.add(name, fmt.Sprintf("%.0f events/s", rate), fmt.Sprintf("≥ %.0f events/s", target), rate >= target, "in "+ms(d))
}

func (r *results) print(t *testing.T) {
	var b strings.Builder
	fmt.Fprintf(&b, "\nmachine: %s, %s/%s, %d CPUs, %s\n", cpuModel(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	for _, n := range r.notes {
		fmt.Fprintf(&b, "%s\n", n)
	}
	b.WriteString("\n| Measurement | Result | Target | Met | Detail |\n|---|---|---|---|---|\n")
	for _, row := range r.rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", row[0], row[1], row[2], row[3], row[4])
	}
	t.Log(b.String())
	if len(r.fail) > 0 {
		t.Errorf("targets missed: %s", strings.Join(r.fail, "; "))
	}
}

func ms(d time.Duration) string {
	switch {
	case d >= 10*time.Second:
		return fmt.Sprintf("%.1f s", d.Seconds())
	case d >= time.Second:
		return fmt.Sprintf("%.2f s", d.Seconds())
	default:
		return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
	}
}

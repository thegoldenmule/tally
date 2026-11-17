package system

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store"
)

func (h *handlers) now() time.Time {
	if h.d.Now != nil {
		return h.d.Now()
	}
	return time.Now()
}

// DoctorResult is one doctor check (internal/runtime/doctor.Result; this
// package cannot import it, because doctor imports the CLI client, whose
// tests import the server).
type DoctorResult struct {
	Name   string `json:"name"`
	Status string `json:"status" enum:"ok,warn,fail,skip"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// DoctorReport is `tally doctor --json`.
type DoctorReport struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Version     string         `json:"version"`
	OK          bool           `json:"ok"`
	Results     []DoctorResult `json:"results"`
}

// DoctorOutput is the runDoctor response.
type DoctorOutput struct {
	Body DoctorReport
}

func (h *handlers) getSystem(ctx context.Context, _ *struct{}) (*SystemOutput, error) {
	if h.d.Store == nil {
		return nil, apitypes.NotImplemented("getSystem")
	}
	p := h.d.Paths
	info := SystemInfo{
		Version: h.d.Build.Version, Commit: h.d.Build.Commit, BuildDate: h.d.Build.Date,
		OS: goruntime.GOOS, Arch: goruntime.GOARCH, DataDir: p.DataDir, StartedAt: h.d.StartedAt,
		Backups: []BackupInfo{},
	}
	if h.d.Updates != nil {
		info.Update = h.d.Updates.Status()
	}
	for _, f := range []string{p.DB, p.DB + "-wal"} {
		if fi, err := os.Stat(f); err == nil {
			info.DBSizeBytes += fi.Size()
		}
	}
	if err := h.d.Store.ReadDB().QueryRowContext(ctx, `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&info.SchemaVersion); err != nil {
		return nil, huma.Error500InternalServerError("schema version", err)
	}
	n, err := h.d.Store.MaxSeq(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("event count", err)
	}
	info.EventCount = n
	info.SpoolBacklog = countFiles(p.SpoolIncoming)
	info.Quarantined = countFiles(p.SpoolQuarantine)
	info.Backups = listBackups(p.Backups)
	if info.LastPurge, err = h.d.Store.LastPurge(); err != nil {
		slog.Warn("system: last purge", "err", err) // Settings → System still loads
	}
	return &SystemOutput{Body: info}, nil
}

func countFiles(dir string) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}

// backupReason classifies a file in the backups directory by its name: the
// daily, pre-migrate and manual database copies, and the rollback exports.
func backupReason(name string) (string, bool) {
	switch {
	case strings.HasPrefix(name, "daily-") && strings.HasSuffix(name, ".db"):
		return "daily", true
	case strings.HasPrefix(name, "pre-migrate-") && strings.HasSuffix(name, ".db"):
		return "pre-migrate", true
	case strings.HasPrefix(name, "manual-") && strings.HasSuffix(name, ".db"):
		return "manual", true
	case strings.HasPrefix(name, "rollback-"):
		return "rollback", true
	}
	return "", false
}

// listBackups lists the backup files, newest first.
func listBackups(dir string) []BackupInfo {
	out := []BackupInfo{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		reason, ok := backupReason(e.Name())
		if !ok || e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupInfo{Path: filepath.Join(dir, e.Name()), Reason: reason, CreatedAt: fi.ModTime().UTC(), SizeBytes: fi.Size()})
	}
	slices.SortFunc(out, func(a, b BackupInfo) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.Path, a.Path)
	})
	return out
}

func (h *handlers) createBackup(ctx context.Context, _ *struct{}) (*BackupOutput, error) {
	if h.d.Store == nil {
		return nil, apitypes.NotImplemented("createBackup")
	}
	now := h.now()
	stamp := "manual-" + now.UTC().Format("20060102-150405")
	dest := filepath.Join(h.d.Paths.Backups, stamp+".db")
	for i := 2; ; i++ {
		if _, err := os.Stat(dest); err != nil {
			break
		}
		dest = filepath.Join(h.d.Paths.Backups, fmt.Sprintf("%s-%d.db", stamp, i))
	}
	if err := h.d.Store.Backup(ctx, dest); err != nil {
		return nil, huma.Error500InternalServerError("backup", err)
	}
	d, err := events.NewDraft(events.SystemStream, events.SystemBackupCreatedV1{Path: dest, Reason: "manual"},
		events.Meta{OccurredAt: now.UTC(), Source: events.SourceUser, Actor: events.ActorFrom(ctx)})
	if err == nil {
		_, err = h.d.Store.Append(ctx, []events.Draft{d})
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("record backup", err)
	}
	fi, err := os.Stat(dest)
	if err != nil {
		return nil, huma.Error500InternalServerError("backup", err)
	}
	return &BackupOutput{Body: BackupInfo{Path: dest, Reason: "manual", CreatedAt: fi.ModTime().UTC(), SizeBytes: fi.Size()}}, nil
}

func (h *handlers) rebuildProjections(ctx context.Context, in *RebuildInput) (*RebuildOutput, error) {
	if h.d.Store == nil {
		return nil, apitypes.NotImplemented("rebuildProjections")
	}
	if !h.rebuildMu.TryLock() {
		return nil, huma.Error409Conflict("a rebuild is already running")
	}
	defer h.rebuildMu.Unlock()
	var names []string
	if in.Body != nil && in.Body.Projection != "" {
		names = []string{in.Body.Projection}
	}
	skippedBefore := sumSkipped(h.d.Store.Skipped())
	start := h.now()
	done, err := h.d.Store.Rebuild(ctx, names...)
	switch {
	case errors.Is(err, projections.ErrUnknownProjector):
		return nil, huma.Error404NotFound(err.Error())
	case err != nil:
		return nil, huma.Error500InternalServerError("rebuild", err)
	}
	n, err := h.d.Store.MaxSeq(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("rebuild", err)
	}
	return &RebuildOutput{Body: RebuildResult{
		Projections: nonNil(done), Events: n, Skipped: int64(sumSkipped(h.d.Store.Skipped()) - skippedBefore),
		DurationMS: h.now().Sub(start).Milliseconds(),
	}}, nil
}

func sumSkipped(m map[projections.SkipKey]int) int {
	t := 0
	for _, n := range m {
		t += n
	}
	return t
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (h *handlers) purgeBlobs(ctx context.Context, in *PurgeInput) (*PurgeOutput, error) {
	if h.d.Store == nil {
		return nil, apitypes.NotImplemented("purgeBlobs")
	}
	body := in.Body
	if body.Before.IsZero() {
		return nil, huma.Error422UnprocessableEntity("before is required: the instant blobs older than are purged")
	}
	cutoff, err := store.CheckPurgeCutoff(body.Before, h.now())
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("before must not be in the future: " + err.Error())
	}
	kinds := slices.Clone(store.TextBlobKinds)
	if body.Kind != "" {
		k := store.BlobKind(body.Kind)
		if !slices.Contains(kinds, k) {
			return nil, huma.Error400BadRequest(fmt.Sprintf("unknown blob kind %q", body.Kind))
		}
		kinds = []store.BlobKind{k}
	}
	// The sizes are read first: once purged they are gone. A blob written
	// meanwhile has a recent created_at, so it is not in the cutoff.
	var res PurgeResult
	for _, k := range kinds {
		var bytes int64
		_ = h.d.Store.ReadDB().QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(bytes)), 0) FROM blobs WHERE kind = ? AND created_at < ?`,
			string(k), store.FormatTime(cutoff)).Scan(&bytes)
		res.Bytes += bytes
	}
	// store.Purge also truncates the WAL, deletes the rollback artifacts
	// from before the cutoff, records the purge (getSystem's last_purge)
	// and logs it without text: there is no purge event type.
	rec, err := store.Purge(ctx, h.d.Store, kinds, cutoff, store.PurgeUser)
	if err != nil {
		return nil, huma.Error500InternalServerError("purge", err)
	}
	res.Deleted, res.Artifacts = rec.Deleted, rec.Artifacts
	if res.Deleted == 0 {
		res.Bytes = 0
	}
	return &PurgeOutput{Body: res}, nil
}

func (h *handlers) listEvents(ctx context.Context, in *EventsInput) (*EventsOutput, error) {
	if h.d.Store == nil {
		return nil, apitypes.NotImplemented("listEvents")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 100
	}
	evs, err := h.d.Store.ReadAfter(ctx, in.AfterSeq, limit)
	if err != nil {
		return nil, huma.Error500InternalServerError("read events", err)
	}
	page := EventsPage{Events: nonNil(evs), NextAfterSeq: in.AfterSeq}
	if n := len(evs); n > 0 {
		page.NextAfterSeq = evs[n-1].Seq
	}
	return &EventsOutput{Body: page}, nil
}

func (h *handlers) runDoctor(ctx context.Context, _ *struct{}) (*DoctorOutput, error) {
	if h.d.Doctor == nil {
		return nil, apitypes.NotImplemented("runDoctor")
	}
	r, err := h.d.Doctor(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("doctor", err)
	}
	r.Results = nonNil(r.Results)
	return &DoctorOutput{Body: r}, nil
}

package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/store"
)

// Commands that change state the daemon owns (the Claude plugin, updates,
// projections, blobs) go through its API when it runs, so the daemon's own
// view (status checks, SSE, the single writer) stays consistent; without a
// daemon they use the direct path they always had.

// daemonFor returns a client for the daemon of p when one is running and
// healthy, else nil.
func daemonFor(ctx context.Context, p runtime.Paths) *client.Client {
	c, err := client.Connect(p)
	if err != nil {
		return nil
	}
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := c.Health(hctx); err != nil {
		return nil
	}
	return c
}

// claudePaths resolves the data layout of the claude subcommands.
func claudePaths() (runtime.Paths, error) {
	dir, err := claudeDataDirAbs(claudeDataDir)
	if err != nil {
		return runtime.Paths{}, err
	}
	return runtime.NewPaths(dir, exeSuffix()), nil
}

// claudeLocked runs one plugin action under <data>/claude-plugin.lock, the
// lock the daemon takes for a UI action, so the two never run the claude CLI
// at once. The action itself always runs here, with the caller's PATH and
// CLAUDE_CONFIG_DIR; afterwards a running daemon is asked to refresh its
// cached integration status.
func claudeLocked(cmd *cobra.Command, fn func() error) error {
	p, err := claudePaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return err
	}
	unlock, err := lockPluginFile(contextOf(cmd), p.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	err = fn()
	if c := daemonFor(contextOf(cmd), p); c != nil {
		// A plain authenticated GET: the daemon re-reads the plugin state and emits its status event.
		_ = c.Do(contextOf(cmd), http.MethodGet, "/api/integrations/claude", nil)
	}
	return err
}

// errPluginBusy is lockPluginFile's answer when another plugin action keeps
// the lock.
var errPluginBusy = errors.New("another plugin action is running (in the UI or another command); try again when it finishes")

// lockPluginFile takes <data>/claude-plugin.lock, waiting briefly
// (system.PluginLockWait): the daemon's re-render after an MCP switch
// change holds it for one render.
func lockPluginFile(ctx context.Context, dataDir string) (unlock func(), err error) {
	fl := flock.New(system.PluginLockPath(dataDir))
	lctx, cancel := context.WithTimeout(ctx, system.PluginLockWait)
	defer cancel()
	ok, err := fl.TryLockContext(lctx, 20*time.Millisecond)
	if errors.Is(err, context.DeadlineExceeded) {
		ok, err = false, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", fl.Path(), err)
	}
	if !ok {
		return nil, errPluginBusy
	}
	return func() { _ = fl.Unlock() }, nil
}

// longClient lifts the default request timeout: an update download or a
// rebuild takes longer than the 10 s of a status call.
func longClient(c *client.Client) *client.Client {
	c.SetTimeout(10 * time.Minute)
	return c
}

// updateDaemon returns the running daemon's client for the update commands,
// or nil. An explicit --source or --channel means "this source, now": those
// run directly.
func updateDaemon(cmd *cobra.Command) *client.Client {
	for _, f := range []string{"source", "channel"} {
		if fl := cmd.Flag(f); fl != nil && fl.Changed {
			return nil
		}
	}
	p, err := updatePaths()
	if err != nil {
		return nil
	}
	if c := daemonFor(contextOf(cmd), p); c != nil {
		return longClient(c)
	}
	return nil
}

// updateAction POSTs /api/system/update/<action> and returns the status.
func updateAction(cmd *cobra.Command, c *client.Client, action string) (apitypes.UpdateStatus, error) {
	var st apitypes.UpdateStatus
	err := c.DoJSON(contextOf(cmd), http.MethodPost, "/api/system/update/"+action, nil, &st)
	if err == nil && st.Error != "" {
		err = errors.New(st.Error)
	}
	return st, err
}

// rebuildViaDaemon runs POST /api/system/rebuild once per named projection
// (once for all when none is named).
func rebuildViaDaemon(cmd *cobra.Command, c *client.Client, names []string) error {
	if len(names) == 0 {
		names = []string{""}
	}
	for _, n := range names {
		var res struct {
			Projections []string `json:"projections"`
			Events      int64    `json:"events"`
			Skipped     int64    `json:"skipped"`
		}
		body := map[string]string{}
		if n != "" {
			body["projection"] = n
		}
		if err := c.DoJSON(contextOf(cmd), http.MethodPost, "/api/system/rebuild", body, &res); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "rebuilt %s from %d events\n", strings.Join(res.Projections, ", "), res.Events)
	}
	return nil
}

// daemonZone is the daemon's timezone setting as a location (the OS local
// zone when it cannot be read or resolved).
func daemonZone(cmd *cobra.Command, c *client.Client) *time.Location {
	var s struct {
		Timezone string `json:"timezone"`
	}
	if err := c.Do(contextOf(cmd), http.MethodGet, "/api/settings", &s); err != nil {
		return time.Local
	}
	return zoneOf(s.Timezone)
}

// purgeViaDaemon runs POST /api/system/purge with the instant computed
// here: once without a kind for every text kind (--kind text, one purge in
// the daemon's audit record), else once per kind. The API takes the
// free-text kinds only; anything else needs the daemon stopped.
func purgeViaDaemon(cmd *cobra.Command, c *client.Client, kinds []store.BlobKind, before time.Time) error {
	var deleted int64
	reqs := kinds
	if all := store.TextBlobKinds; len(kinds) == len(all) && !slices.ContainsFunc(all, func(k store.BlobKind) bool { return !slices.Contains(kinds, k) }) {
		reqs = []store.BlobKind{""}
	}
	for _, k := range reqs {
		var res struct {
			Deleted int64 `json:"deleted"`
		}
		body := map[string]string{"before": before.UTC().Format(time.RFC3339)}
		if k != "" {
			body["kind"] = string(k)
		}
		if err := c.DoJSON(contextOf(cmd), http.MethodPost, "/api/system/purge", body, &res); err != nil {
			var se *client.StatusError
			if errors.As(err, &se) && (se.Status == http.StatusBadRequest || se.Status == http.StatusUnprocessableEntity) {
				return fmt.Errorf("%w (stop the daemon to purge kind %q)", err, k)
			}
			return err
		}
		deleted += res.Deleted
	}
	fmt.Fprintf(cmd.OutOrStdout(), "purged %d blobs created before %s (by the daemon)\n", deleted, before.Format(time.RFC3339))
	return nil
}

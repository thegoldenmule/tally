package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tally/internal/api/apitypes"
	"tally/internal/claudeplugin"
	"tally/internal/runtime"
	"tally/internal/runtime/client"
	"tally/internal/store"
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

// claudeDaemon returns the running daemon's client for the claude commands,
// or nil.
func claudeDaemon(cmd *cobra.Command) *client.Client {
	p, err := claudePaths()
	if err != nil {
		return nil
	}
	return daemonFor(contextOf(cmd), p)
}

// claudeAction runs install, repair or uninstall through the daemon and
// returns the fresh status. A claude CLI that is missing prints the manual
// commands the daemon sent and returns [claudeplugin.ErrCLINotFound], like
// the direct path.
func claudeAction(cmd *cobra.Command, c *client.Client, action string) (claudeplugin.Status, error) {
	var st claudeplugin.Status
	err := c.DoJSON(contextOf(cmd), http.MethodPost, "/api/integrations/claude/"+action, nil, &st)
	var se *client.StatusError
	if errors.As(err, &se) && se.Status == http.StatusFailedDependency {
		if strings.Contains(se.Detail, "not found on PATH") {
			fmt.Fprintln(cmd.OutOrStdout(), "The claude CLI was not found on PATH. Run these commands yourself:")
			for _, m := range se.Messages {
				fmt.Fprintln(cmd.OutOrStdout(), "  "+m)
			}
			return st, claudeplugin.ErrCLINotFound
		}
		return st, fmt.Errorf("claude plugin %s failed: %s", action, se.Detail)
	}
	return st, err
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

// purgeViaDaemon runs POST /api/system/purge once per kind. The API takes a
// local date and the free-text kinds; anything else needs the daemon stopped.
func purgeViaDaemon(cmd *cobra.Command, c *client.Client, kinds []store.BlobKind, before string) error {
	if _, err := time.ParseInLocation("2006-01-02", before, time.Local); err != nil {
		return fmt.Errorf("while the daemon runs, --before must be a date (YYYY-MM-DD); stop the daemon to purge before an instant")
	}
	var deleted int64
	for _, k := range kinds {
		var res struct {
			Deleted int64 `json:"deleted"`
		}
		body := map[string]string{"kind": string(k), "before": before}
		if err := c.DoJSON(contextOf(cmd), http.MethodPost, "/api/system/purge", body, &res); err != nil {
			var se *client.StatusError
			if errors.As(err, &se) && (se.Status == http.StatusBadRequest || se.Status == http.StatusUnprocessableEntity) {
				return fmt.Errorf("%w (stop the daemon to purge kind %q)", err, k)
			}
			return err
		}
		deleted += res.Deleted
	}
	fmt.Fprintf(cmd.OutOrStdout(), "purged %d blobs created before %s (by the daemon)\n", deleted, before)
	return nil
}

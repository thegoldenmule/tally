package compose

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
)

// mcpRerender re-renders the Claude plugin when the mcp.enabled setting
// changes, so .mcp.json appears or goes within one render
// (docs/MCP-PLAN.md §3). [mcpRerender.Observe] runs on the store's
// OnAppend path and never blocks; [mcpRerender.Run] renders on its own
// goroutine. Changes that arrive while a render runs collapse into one
// more render.
type mcpRerender struct {
	wake chan struct{}
	done chan struct{}
}

func newMCPRerender() *mcpRerender {
	return &mcpRerender{wake: make(chan struct{}, 1), done: make(chan struct{})}
}

// isMCPSetting reports whether a settings.changed key is the MCP switch.
// The settings API records it as "mcp.enabled"; a whole-group key is
// matched too.
func isMCPSetting(key string) bool {
	return key == "mcp" || strings.HasPrefix(key, "mcp.")
}

// Observe asks for a render when envs hold a settings.changed for the MCP
// switch.
func (r *mcpRerender) Observe(envs []events.Envelope) {
	for _, e := range envs {
		if e.Type != events.TypeSettingsChanged {
			continue
		}
		var v events.SettingsChangedV1
		if json.Unmarshal(e.Data, &v) != nil || !isMCPSetting(v.Key) {
			continue
		}
		select {
		case r.wake <- struct{}{}:
		default: // a render is already due
		}
		return
	}
}

// Run calls render once per request until ctx ends, then closes done.
func (r *mcpRerender) Run(ctx context.Context, log *slog.Logger, render func(context.Context) error) {
	defer close(r.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		}
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := render(rctx); err != nil {
			log.Warn("re-render claude plugin after an MCP setting change", "err", err)
		}
		cancel()
	}
}

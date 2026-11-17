package codexsvc

import (
	"context"
	"os"

	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/sources/codex"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update"
)

// HomeFor is the Codex home the daemon of data directory p reads, for code
// outside the daemon (tally commands, the doctor): the codex.home setting
// stored in p's database, else $CODEX_HOME, else ~/.codex
// (codex.DefaultHome, as the daemon resolves it from its live settings).
func HomeFor(ctx context.Context, p runtime.Paths) string {
	return codex.DefaultHome(storedHome(ctx, p))
}

// storedHome reads codex.home from p's database read-only; "" without a
// database or the setting.
func storedHome(ctx context.Context, p runtime.Paths) string {
	if _, err := os.Stat(p.DB); err != nil {
		return ""
	}
	d, err := store.OpenReadOnly(ctx, p.DB)
	if err != nil {
		return ""
	}
	defer d.Close()
	s, err := settings.Load(ctx, d.ReadDB(), update.DefaultSource)
	if err != nil {
		return ""
	}
	return s.Codex.Home
}

// NewClient returns the codex CLI client for data directory p: every codex
// call gets CODEX_HOME = [HomeFor] (unless cfg.Home is set, as the daemon
// does from its live settings), and `codex mcp add|remove` hold
// codexcli.LockPath(p.DataDir) (unless cfg.LockFile is set). So `tally
// install`, `tally codex mcp on|off`, the doctor and Settings → Integrations
// act on the same Codex config, one at a time.
func NewClient(p runtime.Paths, cfg codexcli.Config) *codexcli.Client {
	if cfg.Home == nil {
		cfg.Home = func(ctx context.Context) string { return HomeFor(ctx, p) }
	}
	if cfg.LockFile == "" && p.DataDir != "" {
		cfg.LockFile = codexcli.LockPath(p.DataDir)
	}
	return codexcli.New(cfg)
}

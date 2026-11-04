// Command stubdaemon is the stub daemon binary of the internal/update
// integration tests (PLAN.md §15.3 row G). Tests build it once per version
// with
//
//	go build -ldflags "-X main.version=1.1.0" ./testdata/stubdaemon
//
// and install it as <data>/bin/tally. `stubdaemon daemon --data-dir <d>
// [--takeover <pid>]` runs the real update.Startup step and then behaves as
// $STUB_MODE_<version with dots as underscores> says (e.g. STUB_MODE_1_1_0;
// default ok), so one environment can make the new version crash while the
// old one stays healthy:
//
//	ok     waits $STUB_HEALTH_AFTER (default 100ms), writes update-ok, exits 0
//	crash  exits 3 before update-ok
//	hang   never writes update-ok (until killed)
//
// `stubdaemon --version` prints the version. Every start is logged to
// <data>/stub.log.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/update"
)

var version = "0.0.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(version)
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "daemon" {
		fmt.Fprintln(os.Stderr, "usage: stubdaemon daemon --data-dir <dir> [--takeover <pid>]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "")
	takeover := fs.Int("takeover", 0, "")
	_ = fs.Parse(os.Args[2:])
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	p := runtime.NewPaths(*dataDir, suffix)
	mode := os.Getenv("STUB_MODE_" + strings.ReplaceAll(version, ".", "_"))
	if mode == "" {
		mode = "ok"
	}
	logf(p, "start version=%s mode=%s takeover=%d", version, mode, *takeover)

	ctx := context.Background()
	res, err := update.Startup(ctx, update.StartupOptions{Paths: p, CurrentVersion: version})
	if err != nil {
		logf(p, "startup error: %v", err)
		os.Exit(2)
	}
	if res.Decision == update.Restart {
		logf(p, "rolled back")
		os.Exit(update.ExitRestart)
	}
	if res.Updated != nil {
		logf(p, "updated from=%s to=%s", res.Updated.From, res.Updated.To)
	}
	switch mode {
	case "crash":
		logf(p, "crash")
		os.Exit(3)
	case "hang":
		logf(p, "hang")
		time.Sleep(time.Hour)
		os.Exit(4)
	}
	after := 100 * time.Millisecond
	if v := os.Getenv("STUB_HEALTH_AFTER"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			after = d
		}
	}
	marked, err := update.WatchHealth(ctx, p.UpdateState, version, after, nil)
	if err != nil {
		logf(p, "health error: %v", err)
		os.Exit(2)
	}
	logf(p, "ok marked=%t", marked)
}

func logf(p runtime.Paths, format string, args ...any) {
	f, err := os.OpenFile(filepath.Join(p.DataDir, "stub.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%d "+format+"\n", append([]any{os.Getpid()}, args...)...)
}

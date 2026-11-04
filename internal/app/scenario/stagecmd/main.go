// Command stagecmd prepares a data directory from a C5 day scenario for
// the Playwright `daemon` project (ui/playwright.config.ts): it writes the
// scenario's events into a new database and its spool records into
// spool/incoming, so the daemon started next ingests them. Development and
// test use only; it refuses a data directory that already has a database.
//
//	go run ./internal/app/scenario/stagecmd -scenario single-repo -data-dir /tmp/x
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/runtime"
)

func main() {
	name := flag.String("scenario", "single-repo", "scenario directory name under testdata/fixtures/days")
	dataDir := flag.String("data-dir", "", "data directory to prepare (required, must not hold a database)")
	flag.Parse()
	if err := run(*name, *dataDir); err != nil {
		fmt.Fprintln(os.Stderr, "stagecmd:", err)
		os.Exit(1)
	}
}

func run(name, dataDir string) error {
	if dataDir == "" || !filepath.IsAbs(dataDir) {
		return fmt.Errorf("-data-dir must be an absolute path")
	}
	p := runtime.NewPaths(dataDir, "")
	if _, err := os.Stat(p.DB); err == nil {
		return fmt.Errorf("%s already has a database", dataDir)
	}
	root, err := scenario.Root()
	if err != nil {
		return err
	}
	sc, err := scenario.Load(filepath.Join(root, name))
	if err != nil {
		return err
	}
	return scenario.Stage(context.Background(), sc, p)
}

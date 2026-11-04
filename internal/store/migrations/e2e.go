//go:build tally_e2e

package migrations

import (
	"io/fs"
	"testing/fstest"
)

// e2eProbe, set with -ldflags "-X github.com/thegoldenmule/tally/internal/store/migrations.e2eProbe=1"
// in a binary built with the tally_e2e tag, adds the probe migration
// [E2EProbeVersion]. The Phase 3 real-update test (internal/app/compose)
// builds vN without it and vN+1 with it, so the update migrates the
// database. Release builds never have the tag.
var e2eProbe string

// E2EProbeVersion is the probe migration's version.
const E2EProbeVersion = 99990

func init() {
	if e2eProbe != "1" {
		return
	}
	m := fstest.MapFS{}
	_ = fs.WalkDir(embedded, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(embedded, p)
		if err != nil {
			return err
		}
		m[p] = &fstest.MapFile{Data: b, Mode: 0o644}
		return nil
	})
	m["99990_e2e_probe.sql"] = &fstest.MapFile{Mode: 0o644, Data: []byte(
		"-- +goose Up\nCREATE TABLE e2e_probe (id INTEGER PRIMARY KEY);\n\n-- +goose Down\nDROP TABLE e2e_probe;\n")}
	FS = m
}

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime/autostart"
)

func TestDryRunRendersWithoutRegistering(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	m, all, editor, err := DryRun(dir, home, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0] != m || editor == nil || m.Supervised() {
		t.Fatalf("managers %v, editor %v, supervised %v", all, editor, m.Supervised())
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("installed before Install")
	}
	spec := autostart.Spec{Exe: filepath.Join(home, "bin", "tally"), DataDir: filepath.Join(home, "data")}
	if _, err := m.Install(spec); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(m.Location())
	if err != nil || !strings.Contains(string(b), spec.Exe) || !strings.Contains(string(b), spec.DataDir) {
		t.Fatalf("rendered %q (%v)", b, err)
	}
	if !strings.HasPrefix(m.Location(), dir) {
		t.Fatalf("%s is outside %s", m.Location(), dir)
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("still installed after Uninstall")
	}
	if _, _, _, err := DryRun("relative", home, ""); err == nil {
		t.Fatal("a relative dry-run directory must be refused")
	}
}

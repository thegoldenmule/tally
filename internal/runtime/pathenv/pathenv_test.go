package pathenv

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

func TestSymlink(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the symlink editor is for macOS and Linux")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "data dir", "bin")
	exe := filepath.Join(bin, "tally")
	localBin := filepath.Join(home, ".local", "bin")

	// ~/.local/bin not on PATH: only advice, nothing written.
	s := Symlink{Home: home, PATH: "/usr/bin" + string(os.PathListSeparator) + "/bin"}
	r, err := s.Add(bin, exe)
	if err != nil || r.Changed || !strings.Contains(r.Note, "export PATH='"+bin+"':\"$PATH\"") {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Lstat(s.LinkPath()); !os.IsNotExist(err) {
		t.Fatal("linked although ~/.local/bin is not on PATH")
	}

	s.PATH = "/usr/bin" + string(os.PathListSeparator) + localBin
	r, err = s.Add(bin, exe)
	if err != nil || !r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
	if dest, _ := os.Readlink(s.LinkPath()); dest != exe {
		t.Fatalf("link -> %q", dest)
	}
	if r, _ := s.Add(bin, exe); r.Changed {
		t.Fatal("second add changed something")
	}
	// A stale link (older install elsewhere) is replaced.
	_ = os.Remove(s.LinkPath())
	_ = os.Symlink("/old/tally", s.LinkPath())
	if r, _ := s.Add(bin, exe); !r.Changed {
		t.Fatal("stale link kept")
	}
	// Remove only deletes a link to exe.
	if err := s.Remove(bin, "/someone/else"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(s.LinkPath()); err != nil {
		t.Fatal("removed a link it does not own")
	}
	if err := s.Remove(bin, exe); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(s.LinkPath()); !os.IsNotExist(err) {
		t.Fatal("link not removed")
	}
	// A user's own file is never replaced.
	_ = os.WriteFile(s.LinkPath(), []byte("mine"), 0o755)
	if r, _ := s.Add(bin, exe); r.Changed {
		t.Fatal("clobbered a regular file")
	}
	_ = s.Remove(bin, exe)
	if b, _ := os.ReadFile(s.LinkPath()); string(b) != "mine" {
		t.Fatal("removed a regular file")
	}
	// binDir itself on PATH: nothing to do.
	s.PATH = bin
	if r, _ := s.Add(bin, exe); r.Changed {
		t.Fatal("changed although bin is on PATH")
	}
}

func TestPathLists(t *testing.T) {
	exp := func(s string) string { return strings.ReplaceAll(s, "%LOCALAPPDATA%", `C:\Users\me\AppData\Local`) }
	cases := []struct{ in, want string }{
		{"", `C:\t\bin`},
		{`C:\a;C:\b`, `C:\a;C:\b;C:\t\bin`},
		{`C:\a;`, `C:\a;C:\t\bin`},
	}
	for _, c := range cases {
		if got, ch := AddToList(c.in, `C:\t\bin`, exp); got != c.want || !ch {
			t.Errorf("AddToList(%q) = %q %v", c.in, got, ch)
		}
	}
	for _, already := range []string{`C:\a;c:\T\BIN\`, `"C:\t\bin";C:\a`, `%LOCALAPPDATA%\tally\bin`} {
		dir := `C:\t\bin`
		if strings.Contains(already, "LOCALAPPDATA") {
			dir = `C:\Users\me\AppData\Local\tally\bin`
		}
		if got, ch := AddToList(already, dir, exp); ch || got != already {
			t.Errorf("AddToList(%q) changed to %q", already, got)
		}
	}
	if got, ch := RemoveFromList(`C:\a;C:\t\bin;C:\b;c:\t\bin\`, `C:\t\bin`, nil); !ch || got != `C:\a;C:\b` {
		t.Errorf("RemoveFromList = %q %v", got, ch)
	}
	if got, ch := RemoveFromList(`C:\a`, `C:\t\bin`, nil); ch || got != `C:\a` {
		t.Errorf("RemoveFromList no-op = %q %v", got, ch)
	}
}

func TestRegistryEditor(t *testing.T) {
	reg := winreg.NewMemory()
	broadcasts := 0
	r := Registry{Open: reg.Open, Broadcast: func() error { broadcasts++; return nil }}
	k, _ := reg.Open(winreg.EnvironmentPath)
	_ = k.SetString("Path", `%USERPROFILE%\go\bin`, true)

	res, err := r.Add(`C:\t\bin`, `C:\t\bin\tally.exe`)
	if err != nil || !res.Changed {
		t.Fatal(res, err)
	}
	v, expand, _ := k.GetString("Path")
	if v != `%USERPROFILE%\go\bin;C:\t\bin` || !expand {
		t.Fatalf("Path %q expand=%v", v, expand)
	}
	if res, _ := r.Add(`C:\t\bin`, ""); res.Changed {
		t.Fatal("second add changed Path")
	}
	if err := r.Remove(`C:\t\bin`, ""); err != nil {
		t.Fatal(err)
	}
	v, expand, _ = k.GetString("Path")
	if v != `%USERPROFILE%\go\bin` || !expand || broadcasts != 2 {
		t.Fatalf("after remove %q %v broadcasts=%d", v, expand, broadcasts)
	}

	// No user Path yet: created as REG_EXPAND_SZ, removed again entirely.
	reg2 := winreg.NewMemory()
	r2 := Registry{Open: reg2.Open}
	if _, err := r2.Add(`C:\t\bin`, ""); err != nil {
		t.Fatal(err)
	}
	k2, _ := reg2.Open(winreg.EnvironmentPath)
	if v, expand, _ := k2.GetString("Path"); v != `C:\t\bin` || !expand {
		t.Fatalf("new Path %q %v", v, expand)
	}
	_ = r2.Remove(`C:\t\bin`, "")
	if len(reg2.Values(winreg.EnvironmentPath)) != 0 {
		t.Fatal("empty Path value left behind")
	}
}

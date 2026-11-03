package winreg

import (
	"errors"
	"fmt"
	"os"
	goruntime "runtime"
	"slices"
	"testing"
)

func exercise(t *testing.T, open Opener, path, name string) {
	t.Helper()
	k, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	t.Cleanup(func() { _ = k.DeleteValue(name) })
	if _, _, err := k.GetString(name); !errors.Is(err, ErrNotExist) {
		t.Fatalf("missing value: %v", err)
	}
	if err := k.SetString(name, `"C:\Program Files\x.exe" start`, false); err != nil {
		t.Fatal(err)
	}
	if v, exp, err := k.GetString(name); err != nil || exp || v != `"C:\Program Files\x.exe" start` {
		t.Fatalf("read back %q %v %v", v, exp, err)
	}
	if err := k.SetString(name, `%USERPROFILE%\bin`, true); err != nil {
		t.Fatal(err)
	}
	if v, exp, err := k.GetString(name); err != nil || !exp || v != `%USERPROFILE%\bin` {
		t.Fatalf("expand read back %q %v %v", v, exp, err)
	}
	if err := k.DeleteValue(name); err != nil {
		t.Fatal(err)
	}
	if err := k.DeleteValue(name); err != nil {
		t.Fatal("deleting a missing value:", err)
	}
	if _, _, err := k.GetString(name); !errors.Is(err, ErrNotExist) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestMemory(t *testing.T) {
	m := NewMemory()
	exercise(t, m.Open, RunKeyPath, "tally")
	k, _ := m.Open(RunKeyPath)
	_ = k.SetString("b", "1", false)
	_ = k.SetString("a", "2", false)
	if got := m.Values(RunKeyPath); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("values %v", got)
	}
}

// TestRealRegistryReadBack writes, reads back and removes a throwaway value
// under the real HKCU Run and Environment keys. It runs only on Windows CI
// (CI=true), never on a developer's machine, and uses a unique value name
// that tally itself never uses.
func TestRealRegistryReadBack(t *testing.T) {
	if goruntime.GOOS != "windows" {
		if _, err := OpenCurrentUser(RunKeyPath); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("non-Windows open: %v", err)
		}
		t.Skip("the registry exists only on Windows")
	}
	if os.Getenv("CI") != "true" {
		t.Skip("real registry writes run only on CI (CI=true)")
	}
	name := fmt.Sprintf("tally-ci-test-%d", os.Getpid())
	exercise(t, OpenCurrentUser, RunKeyPath, name)
	exercise(t, OpenCurrentUser, EnvironmentPath, name)
	if err := BroadcastEnvironmentChange(); err != nil {
		t.Logf("WM_SETTINGCHANGE broadcast: %v (no desktop session on the runner?)", err)
	}
}

package winreg

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestFileRoundTrip(t *testing.T) {
	f := &File{Path: filepath.Join(t.TempDir(), "sub", "registry.json")}
	k, err := f.Open(EnvironmentPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.GetString("Path"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("missing value: %v", err)
	}
	if err := k.SetString("Path", `C:\a;%X%`, true); err != nil {
		t.Fatal(err)
	}
	// A second File on the same path (another process) sees the value.
	k2, _ := (&File{Path: f.Path}).Open(EnvironmentPath)
	if v, expand, err := k2.GetString("Path"); err != nil || v != `C:\a;%X%` || !expand {
		t.Fatalf("got %q %v %v", v, expand, err)
	}
	if err := k2.DeleteValue("Path"); err != nil {
		t.Fatal(err)
	}
	if err := k2.DeleteValue("Path"); err != nil {
		t.Fatalf("deleting a missing value: %v", err)
	}
	if _, _, err := k.GetString("Path"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("after delete: %v", err)
	}
}

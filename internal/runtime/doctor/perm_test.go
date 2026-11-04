package doctor

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestInsideProfile(t *testing.T) {
	for dir, want := range map[string]bool{
		`C:\Users\me\AppData\Local\tally`: true,
		`c:/users/ME/appdata/local/tally`: true,
		`C:\Users\me`:                     true,
		`C:\Users\meanwhile\tally`:        false,
		`C:\data\tally`:                   false,
		`D:\Users\me\tally`:               false,
	} {
		if got := insideProfile(dir, `C:\Users\me`, `C:\Users\me\AppData\Local`); got != want {
			t.Errorf("insideProfile(%s) = %v", dir, got)
		}
	}
	if insideProfile(`C:\x`, "", "") {
		t.Error("empty profiles match everything")
	}
}

// TestDataDirOutsideProfileWarns (L9): on Windows a data directory outside
// the user profile is a warning.
func TestDataDirOutsideProfileWarns(t *testing.T) {
	env := testEnv(t)
	if err := os.MkdirAll(env.Paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	env.GOOS = "windows"
	env.Getenv = func(k string) string {
		return map[string]string{"USERPROFILE": `C:\Users\me`, "LOCALAPPDATA": `C:\Users\me\AppData\Local`}[k]
	}
	r := checkDataDir(context.Background(), env)
	if r.Status != Warn || !strings.Contains(r.Detail, "outside your user profile") {
		t.Fatalf("outside: %+v", r)
	}
	env.Getenv = func(string) string { return env.Paths.DataDir }
	if r := checkDataDir(context.Background(), env); r.Status != OK {
		t.Fatalf("inside: %+v", r)
	}
}

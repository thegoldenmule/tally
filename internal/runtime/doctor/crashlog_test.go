package doctor

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const crash = `panic: user typed: deploy the secret project with token abc123 [recovered]
	panic: user typed: deploy the secret project with token abc123
second line of the panic value: more secret text

goroutine 1 [running]:
main.main.func1(0xc000012345, {0x1, 0x2}, ...)
	/src/tally/main.go:12 +0x1f
created by main.main in goroutine 1
	/src/tally/main.go:10 +0x25
tally/internal/x.(*T).Run(0x0?)
	/src/tally/internal/x/x.go:99 +0x88
looks like a frame(with secret text)
exit status 2
`

func TestRedactCrashLog(t *testing.T) {
	var out strings.Builder
	if err := RedactCrashLog(&out, strings.NewReader(crash)); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, secret := range []string{"secret", "abc123", "deploy"} {
		if strings.Contains(got, secret) {
			t.Fatalf("%q survived:\n%s", secret, got)
		}
	}
	for _, kept := range []string{"panic: [REDACTED] [recovered]", "goroutine 1 [running]:", "main.main.func1(0xc000012345, {0x1, 0x2}, ...)",
		"\t/src/tally/main.go:12 +0x1f", "created by main.main in goroutine 1", "tally/internal/x.(*T).Run(0x0?)", "exit status 2"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q dropped:\n%s", kept, got)
		}
	}
	if strings.Count(got, "\n") != strings.Count(crash, "\n") {
		t.Errorf("line count changed:\n%s", got)
	}
	var rt strings.Builder
	_ = RedactCrashLog(&rt, strings.NewReader("panic: runtime error: index out of range [3] with length 2\n"))
	if !strings.Contains(rt.String(), "index out of range [3]") {
		t.Errorf("runtime error dropped: %s", rt.String())
	}
}

// TestWriteBundleRedactsCrashLog (M2): the bundle's crash.log is redacted.
func TestWriteBundleRedactsCrashLog(t *testing.T) {
	env := testEnv(t)
	if err := os.MkdirAll(env.Paths.Logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.Paths.Logs, "crash.log"), []byte(crash), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "b.zip")
	if err := WriteBundle(path, Report{}, env); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	found := false
	for _, f := range zr.File {
		if f.Name != "logs/crash.log" {
			continue
		}
		found = true
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if strings.Contains(string(b), "secret") || !strings.Contains(string(b), "goroutine 1") {
			t.Fatalf("bundle crash.log:\n%s", b)
		}
	}
	if !found {
		t.Fatal("crash.log not in the bundle")
	}
}

package release

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fileSHA returns the hex SHA-256 of a file.
func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// writeDist writes a fake release directory: six archives, checksums.txt
// and a signature file (publish-check does not check the signature itself;
// release/verify does).
func writeDist(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, tg := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
		ext := ".tar.gz"
		if strings.HasPrefix(tg, "windows") {
			ext = ".zip"
		}
		name := "tally_" + version + "_" + tg + ext
		body := []byte("archive " + name)
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(body), name)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt.minisig"), []byte("signature"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestPublishCheck runs release/publish-check.sh, which the release
// workflow's publish job (and the dry run's publish-check job) runs before
// anything is uploaded.
func TestPublishCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script; runs on the ubuntu publish runner")
	}
	for _, tool := range []string{"bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	script, err := filepath.Abs("publish-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir, version, sumsSHA, sigSHA string) (string, error) {
		out, err := exec.Command("bash", script, dir, version, sumsSHA, sigSHA).CombinedOutput()
		return string(out), err
	}
	hashes := func(dir string) (string, string) {
		return fileSHA(t, filepath.Join(dir, "checksums.txt")), fileSHA(t, filepath.Join(dir, "checksums.txt.minisig"))
	}

	dir := writeDist(t, "1.2.0")
	sums, sig := hashes(dir)
	out, err := run(dir, "v1.2.0", sums, sig)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	files := strings.Fields(out)
	if len(files) != 8 || files[0] != "tally_1.2.0_darwin_amd64.tar.gz" || files[7] != "checksums.txt.minisig" {
		t.Fatalf("upload list %q", files)
	}

	// The snapshot version of the dry run works too.
	snap := writeDist(t, "0.0.1-snapshot+abc1234")
	s1, s2 := hashes(snap)
	if out, err := run(snap, "0.0.1-snapshot+abc1234", s1, s2); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	cases := map[string]func() (string, string, string, string){
		"other version": func() (string, string, string, string) { return dir, "1.2.1", sums, sig },
		"checksums changed after verify": func() (string, string, string, string) {
			d := writeDist(t, "1.2.0")
			_, g := hashes(d)
			return d, "1.2.0", sums[:63] + "0", g
		},
		"signature changed after verify": func() (string, string, string, string) {
			d := writeDist(t, "1.2.0")
			c, _ := hashes(d)
			if err := os.WriteFile(filepath.Join(d, "checksums.txt.minisig"), []byte("other"), 0o644); err != nil {
				t.Fatal(err)
			}
			return d, "1.2.0", c, sig
		},
		"tampered archive": func() (string, string, string, string) {
			d := writeDist(t, "1.2.0")
			if err := os.WriteFile(filepath.Join(d, "tally_1.2.0_linux_amd64.tar.gz"), []byte("evil"), 0o644); err != nil {
				t.Fatal(err)
			}
			c, g := hashes(d)
			return d, "1.2.0", c, g
		},
		"extra asset listed": func() (string, string, string, string) {
			d := writeDist(t, "1.2.0")
			f, err := os.OpenFile(filepath.Join(d, "checksums.txt"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(f, "%064x  install.sh\n", 1)
			_ = f.Close()
			c, g := hashes(d)
			return d, "1.2.0", c, g
		},
		"missing verify output": func() (string, string, string, string) { return dir, "1.2.0", "", sig },
	}
	for name, mk := range cases {
		if out, err := run(mk()); err == nil {
			t.Errorf("%s: accepted\n%s", name, out)
		}
	}
}

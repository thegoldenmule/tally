package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aead.dev/minisign"

	"tally/internal/update"
	"tally/internal/update/updatetest"
)

func TestSign(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "test.key")
	raw, err := k.Private.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte("abc  tally_1.0.0_linux_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer

	// A key the binaries do not trust is refused.
	t.Setenv("TALLY_EXTRA_TRUSTED_KEYS", "")
	if err := run(keyFile, sums, "", "1.0.0", "", nil, &warn); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(sums + ".minisig"); !os.IsNotExist(err) {
		t.Fatal("signature written for an untrusted key")
	}
	if err := run(keyFile, sums, "", "", "", nil, &warn); err == nil {
		t.Fatal("missing -version accepted")
	}

	// L12: a key that the previous tag's binaries do not trust only warns.
	t.Setenv("TALLY_EXTRA_TRUSTED_KEYS", k.PublicLine())
	other := updatetest.NewKey(t)
	prev := func(tag string) ([]minisign.PublicKey, error) {
		if tag != "v0.9.0" {
			t.Fatalf("tag %q", tag)
		}
		return []minisign.PublicKey{other.Public}, nil
	}
	warn.Reset()
	if err := run(keyFile, sums, "", "1.0.0", "v0.9.0", prev, &warn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "is not in release/*.pub at v0.9.0") {
		t.Fatalf("no rotation warning: %s", warn.String())
	}
	sig, err := os.ReadFile(sums + ".minisig")
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := os.ReadFile(sums)
	// The trusted comment binds the version (H1).
	if err := update.VerifyReleaseSignature([]minisign.PublicKey{k.Public}, "1.0.0", msg, sig); err != nil {
		t.Fatal(err)
	}
	if err := update.VerifyReleaseSignature([]minisign.PublicKey{k.Public}, "1.0.1", msg, sig); !errors.Is(err, update.ErrVersionMismatch) {
		t.Fatalf("signature not bound to 1.0.0: %v", err)
	}

	// The previous tag trusts the key: no warning. Unreadable tag: a warning.
	warn.Reset()
	same := func(string) ([]minisign.PublicKey, error) { return []minisign.PublicKey{k.Public}, nil }
	if err := run(keyFile, sums, "", "1.0.0", "v0.9.0", same, &warn); err != nil || strings.Contains(warn.String(), "warning") {
		t.Fatalf("%v %s", err, warn.String())
	}
	warn.Reset()
	broken := func(string) ([]minisign.PublicKey, error) { return nil, errors.New("no such tag") }
	if err := run(keyFile, sums, "", "1.0.0", "v0.9.0", broken, &warn); err != nil || !strings.Contains(warn.String(), "could not read") {
		t.Fatalf("%v %s", err, warn.String())
	}

	if err := run("", sums, "", "1.0.0", "", nil, &warn); err == nil {
		t.Fatal("missing key accepted")
	}
}

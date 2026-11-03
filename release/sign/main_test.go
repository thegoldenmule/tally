package main

import (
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

	// A key the binaries do not trust is refused.
	t.Setenv("TALLY_EXTRA_TRUSTED_KEYS", "")
	if err := run(keyFile, sums, "", "t"); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(sums + ".minisig"); !os.IsNotExist(err) {
		t.Fatal("signature written for an untrusted key")
	}

	t.Setenv("TALLY_EXTRA_TRUSTED_KEYS", k.PublicLine())
	if err := run(keyFile, sums, "", "tally 1.0.0"); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(sums + ".minisig")
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := os.ReadFile(sums)
	if err := update.VerifySignature([]minisign.PublicKey{k.Public}, msg, sig); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sig), "trusted comment: tally 1.0.0") {
		t.Fatalf("%s", sig)
	}

	if err := run("", sums, "", ""); err == nil {
		t.Fatal("missing key accepted")
	}
}

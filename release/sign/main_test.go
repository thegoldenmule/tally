package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
	"github.com/thegoldenmule/tally/release/internal/manifest"
)

// checksums returns a well-formed checksums.txt for version.
func checksums(version string) []byte {
	var b strings.Builder
	for i, t := range manifest.Targets {
		fmt.Fprintf(&b, "%064x  %s\n", i+1, manifest.ArchiveName(version, t.OS, t.Arch))
	}
	return []byte(b.String())
}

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
	if err := os.WriteFile(sums, checksums("1.0.0"), 0o644); err != nil {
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
	t.Setenv("TALLY_EXTRA_TRUSTED_KEYS", k.PublicLine())

	// Only the exact checksums.txt of -version is signed, whatever the key.
	for name, body := range map[string][]byte{
		"other version": checksums("1.0.1"),
		"extra asset":   append(checksums("1.0.0"), fmt.Sprintf("%064x  evil.sh\n", 7)...),
		"not checksums": []byte("#!/bin/sh\necho hi\n"),
	} {
		bad := filepath.Join(dir, "bad.txt")
		if err := os.WriteFile(bad, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run(keyFile, bad, "", "1.0.0", "", nil, &warn); err == nil || !strings.Contains(err.Error(), "refusing to sign") {
			t.Errorf("%s: got %v", name, err)
		}
		if _, err := os.Stat(bad + ".minisig"); !os.IsNotExist(err) {
			t.Errorf("%s: signature written", name)
		}
	}
	// The file is checked before the key is read.
	if err := run(filepath.Join(dir, "no-such.key"), filepath.Join(dir, "bad.txt"), "", "1.0.0", "", nil, &warn); err == nil || !strings.Contains(err.Error(), "refusing to sign") {
		t.Fatalf("got %v", err)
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

// The signer duplicates a few internal/update helpers so that it does not
// link internal/update; they must agree.
func TestMatchesUpdater(t *testing.T) {
	k := updatetest.NewKey(t)
	pub, err := os.ReadFile(filepath.Join("..", "minisign.pub"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", string(pub), k.PublicLine(), string(pub) + "\r\n" + k.PublicLine() + ", " + k.PublicLine()} {
		got, gerr := parsePublicKeys(text)
		want, werr := update.ParsePublicKeys(text)
		if (gerr == nil) != (werr == nil) || !slices.EqualFunc(got, want, samePub) {
			t.Errorf("%q: %v %v, updater %v %v", text, got, gerr, want, werr)
		}
	}
	if _, err := parsePublicKeys("not-a-key"); err == nil {
		t.Error("bad key accepted")
	}
	got, err := trustedPublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	want, err := update.TrustedPublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || !slices.EqualFunc(got, want, samePub) {
		t.Errorf("trusted keys %v, updater %v", got, want)
	}
	for _, v := range []string{"1.2.0", "v1.2.0"} {
		if trustedComment(v) != update.TrustedComment(v) {
			t.Errorf("trusted comment %q", trustedComment(v))
		}
	}
	if keyID(k.Public.ID()) != update.KeyID(k.Public.ID()) {
		t.Error("key id format")
	}
}

// The signer holds the secret key in memory, so it links only the standard
// library, minisign and its x/crypto, and the stdlib-only tally/release
// packages: no github.com/thegoldenmule/tally/internal/update and its third-party tree.
func TestSignerDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	allowed := []string{"aead.dev/minisign", "golang.org/x/crypto/", "golang.org/x/sys/", "github.com/thegoldenmule/tally/release", "github.com/thegoldenmule/tally/release/internal/manifest", "github.com/thegoldenmule/tally/release/sign"}
	for _, dep := range strings.Fields(string(out)) {
		if !slices.ContainsFunc(allowed, func(a string) bool {
			return dep == a || (strings.HasSuffix(a, "/") && strings.HasPrefix(dep, a))
		}) {
			t.Errorf("release/sign links %s", dep)
		}
	}
}

func samePub(a, b minisign.PublicKey) bool { return a.Equal(b) }

func TestFilePubKeys(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "prev.pub")
	if err := os.WriteFile(f, []byte("untrusted comment: minisign public key\n"+k.PublicLine()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	keys, err := filePubKeys(f)("v0.9.0")
	if err != nil || len(keys) != 1 || !keys[0].Equal(k.Public) {
		t.Fatalf("%v %v", keys, err)
	}
	if _, err := filePubKeys(filepath.Join(dir, "missing.pub"))("v0.9.0"); err == nil {
		t.Fatal("missing file accepted")
	}
	empty := filepath.Join(dir, "empty.pub")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if keys, err := filePubKeys(empty)("v0.9.0"); err != nil || len(keys) != 0 {
		t.Fatalf("%v %v", keys, err)
	}
}

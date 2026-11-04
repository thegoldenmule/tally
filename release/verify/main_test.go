package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
	"github.com/thegoldenmule/tally/release/internal/manifest"
)

// writeRelease writes a signed release of version into a new directory.
func writeRelease(t *testing.T, k updatetest.Key, version string) string {
	t.Helper()
	dir := t.TempDir()
	var sums bytes.Buffer
	for _, tg := range manifest.Targets {
		name := manifest.ArchiveName(version, tg.OS, tg.Arch)
		body := []byte("archive " + name)
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(body), name)
	}
	if err := os.WriteFile(filepath.Join(dir, update.ChecksumsFile), sums.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sig := k.Sign(sums.Bytes(), update.TrustedComment(version))
	if err := os.WriteFile(filepath.Join(dir, update.SignatureFile), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVerify(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := writeRelease(t, k, "1.2.0")
	var out bytes.Buffer
	if err := run(dir, "1.2.0", k.PublicLine(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "6 archives") || !strings.Contains(out.String(), update.KeyID(k.Public.ID())) {
		t.Fatalf("output %q", out.String())
	}

	// Only release/*.pub is trusted without the dry run's extra key.
	if err := run(dir, "1.2.0", "", &out); !errors.Is(err, update.ErrUntrustedKey) {
		t.Fatalf("throwaway key trusted: %v", err)
	}
	// The signature names 1.2.0 and checksums.txt lists 1.2.0 archives.
	if err := run(dir, "1.2.1", k.PublicLine(), &out); err == nil {
		t.Fatal("wrong version accepted")
	}

	tamper := writeRelease(t, k, "1.2.0")
	name := manifest.ArchiveName("1.2.0", "linux", "amd64")
	if err := os.WriteFile(filepath.Join(tamper, name), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(tamper, "1.2.0", k.PublicLine(), &out); !errors.Is(err, update.ErrChecksumMismatch) {
		t.Fatalf("tampered archive: %v", err)
	}

	missing := writeRelease(t, k, "1.2.0")
	if err := os.Remove(filepath.Join(missing, update.SignatureFile)); err != nil {
		t.Fatal(err)
	}
	if err := run(missing, "1.2.0", k.PublicLine(), &out); err == nil {
		t.Fatal("unsigned release accepted")
	}

	other := updatetest.NewKey(t)
	resigned := writeRelease(t, other, "1.2.0")
	if err := run(resigned, "1.2.0", k.PublicLine(), &out); !errors.Is(err, update.ErrUntrustedKey) {
		t.Fatalf("other key: %v", err)
	}
	if err := run(dir, "1.2.0", "not-a-key", &out); err == nil {
		t.Fatal("bad extra key accepted")
	}
}

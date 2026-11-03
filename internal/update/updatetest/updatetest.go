// Package updatetest builds signed tally releases for tests: ephemeral
// minisign key pairs and release directories in the layout of the
// https:// and file:// update sources (see update.Index). Nothing here
// touches a real signing key.
package updatetest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aead.dev/minisign"
)

// Key is an ephemeral minisign key pair.
type Key struct {
	Public  minisign.PublicKey
	Private minisign.PrivateKey
}

// NewKey generates a key pair in memory.
func NewKey(t testing.TB) Key {
	t.Helper()
	pub, priv, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Key{Public: pub, Private: priv}
}

// PublicLine is the base64 key line of the public key (what the TrustedKeys
// ldflag takes).
func (k Key) PublicLine() string { return k.Public.String() }

// Sign returns a pre-hashed minisign signature of msg with the trusted
// comment trusted (a release uses "tally <version>").
func (k Key) Sign(msg []byte, trusted string) []byte {
	r := minisign.NewReader(bytes.NewReader(msg))
	_, _ = io.Copy(io.Discard, r)
	return r.SignWithComments(k.Private, trusted, "signature from test key")
}

// Release describes a release directory to write.
type Release struct {
	// Tag is the directory name, e.g. "v1.1.0".
	Tag string
	// Binary is the content of the tally executable in the archive.
	Binary []byte
	// OS and Arch default to runtime.GOOS/GOARCH.
	OS, Arch string
	// Key signs checksums.txt; nil writes no checksums.txt.minisig
	// (an unsigned release).
	Key *Key
	// TamperArchive changes the archive after checksums.txt was written
	// (checksum mismatch).
	TamperArchive bool
	// TamperChecksums changes checksums.txt after it was signed (bad
	// signature).
	TamperChecksums bool
	// ArchiveVersion names the archive (default: the tag's version), to
	// build replayed or relabelled releases.
	ArchiveVersion string
	// Comment is the signed trusted comment (default "tally <version>",
	// the tag's version).
	Comment string
}

// ArchiveName is the GoReleaser archive name for version, os and arch.
func ArchiveName(version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("tally_%s_%s_%s%s", strings.TrimPrefix(version, "v"), goos, goarch, ext)
}

// Write writes r to base/<tag>/ and returns the archive path.
func Write(t testing.TB, base string, r Release) string {
	t.Helper()
	if r.OS == "" {
		r.OS = runtime.GOOS
	}
	if r.Arch == "" {
		r.Arch = runtime.GOARCH
	}
	dir := filepath.Join(base, r.Tag)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	av := r.ArchiveVersion
	if av == "" {
		av = r.Tag
	}
	if r.Comment == "" {
		r.Comment = "tally " + strings.TrimPrefix(r.Tag, "v")
	}
	name := ArchiveName(av, r.OS, r.Arch)
	exe := "tally"
	if r.OS == "windows" {
		exe = "tally.exe"
	}
	archive := Archive(t, name, exe, r.Binary)
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), name)
	write(t, filepath.Join(dir, "checksums.txt"), []byte(sums))
	if r.Key != nil {
		write(t, filepath.Join(dir, "checksums.txt.minisig"), r.Key.Sign([]byte(sums), r.Comment))
	}
	if r.TamperChecksums {
		write(t, filepath.Join(dir, "checksums.txt"), []byte(sums+fmt.Sprintf("%x  extra.txt\n", sha256.Sum256(nil))))
	}
	if r.TamperArchive {
		archive = Archive(t, name, exe, append(append([]byte(nil), r.Binary...), "tampered"...))
	}
	p := filepath.Join(dir, name)
	write(t, p, archive)
	return p
}

// Archive builds a .tar.gz or .zip (by name) holding one executable.
func Archive(t testing.TB, name, exe string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if strings.HasSuffix(name, ".zip") {
		zw := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: exe, Method: zip.Deflate}
		h.SetMode(0o755)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		mode int64
		data []byte
	}{{"README.md", 0o644, []byte("tally\n")}, {exe, 0o755, content}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func write(t testing.TB, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

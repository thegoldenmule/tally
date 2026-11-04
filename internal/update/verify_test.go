package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

func TestVerifyArchive(t *testing.T) {
	a, b := updatetest.NewKey(t), updatetest.NewKey(t)
	archive := []byte("archive bytes")
	name := "tally_1.1.0_linux_amd64.tar.gz"
	sums := []byte(fmt.Sprintf("%x  %s\n%x  other.zip\n", sha256.Sum256(archive), name, sha256.Sum256(nil)))
	sig := a.Sign(sums, "tally 1.1.0")

	cases := []struct {
		name    string
		keys    []minisign.PublicKey
		version string
		asset   string
		archive []byte
		sums    []byte
		sig     []byte
		want    error
	}{
		{"valid", keys(a), "1.1.0", name, archive, sums, sig, nil},
		{"v prefix", keys(a), "v1.1.0", name, archive, sums, sig, nil},
		{"rotation: second trusted key", keys(b, a), "1.1.0", name, archive, sums, sig, nil},
		{"untrusted key", keys(b), "1.1.0", name, archive, sums, sig, ErrUntrustedKey},
		{"unsigned", keys(a), "1.1.0", name, archive, sums, nil, ErrUnsigned},
		{"no checksums", keys(a), "1.1.0", name, archive, nil, sig, ErrUnsigned},
		{"tampered checksums", keys(a), "1.1.0", name, archive, append(append([]byte(nil), sums...), "x"...), sig, ErrBadSignature},
		{"garbage signature", keys(a), "1.1.0", name, archive, sums, []byte("untrusted comment: x\nnot base64\n"), ErrBadSignature},
		{"tampered archive", keys(a), "1.1.0", name, []byte("archive bytez"), sums, sig, ErrChecksumMismatch},
		{"no trusted keys", nil, "1.1.0", name, archive, sums, sig, ErrNoTrustedKeys},
		// H1: the signature binds the version through the trusted comment.
		{"signed for another version", keys(a), "1.1.0", name, archive, sums, a.Sign(sums, "tally 1.0.5"), ErrVersionMismatch},
		{"comment with extra text", keys(a), "1.1.0", name, archive, sums, a.Sign(sums, "tally 1.1.0 extra"), ErrVersionMismatch},
		{"generic comment", keys(a), "1.1.0", name, archive, sums, a.Sign(sums, "timestamp:1793700000"), ErrVersionMismatch},
		{"replayed under a newer version", keys(a), "9.9.9", name, archive, sums, sig, ErrWrongAsset},
		{"wrong platform", keys(a), "1.1.0", "tally_1.1.0_linux_arm64.tar.gz", archive, sums, sig, ErrWrongAsset},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := VerifyArchive(c.keys, c.version, "linux", "amd64", c.asset, c.archive, c.sums, c.sig)
			if c.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if c.want != ErrNoTrustedKeys && !errors.Is(err, ErrVerification) {
				t.Fatalf("%v does not wrap ErrVerification", err)
			}
		})
	}
	if err := VerifyChecksum("missing.tar.gz", archive, sums); !errors.Is(err, ErrChecksumMissing) {
		t.Fatalf("missing entry: %v", err)
	}
	// Exact name match: a prefix or suffix of a listed name is not a match.
	if err := VerifyChecksum("tally_1.1.0_linux_amd64.tar", archive, sums); !errors.Is(err, ErrChecksumMissing) {
		t.Fatalf("prefix matched: %v", err)
	}
	// "*name" (binary mode marker) and CRLF line endings are accepted.
	crlf := []byte(fmt.Sprintf("%x *%s\r\n", sha256.Sum256(archive), name))
	if err := VerifyChecksum(name, archive, crlf); err != nil {
		t.Fatal(err)
	}
}

// The validator chain refuses everything until it is bound to a version,
// and then only that version's archive and signature.
func TestValidatorBinding(t *testing.T) {
	a := updatetest.NewKey(t)
	archive := []byte("x")
	name := ArchiveName("1.1.0", "linux", "amd64")
	sums := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), name))
	v := &Validator{Keys: keys(a)}
	if err := v.Validate(ChecksumsFile, sums, a.Sign(sums, "tally 1.1.0")); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("unbound validator: %v", err)
	}
	v.Expect("1.1.0", "linux", "amd64")
	if err := v.Validate(ChecksumsFile, sums, a.Sign(sums, "tally 1.1.0")); err != nil {
		t.Fatal(err)
	}
	if err := v.Validate(name, archive, sums); err != nil {
		t.Fatal(err)
	}
	if err := v.Validate(ChecksumsFile, sums, a.Sign(sums, "tally 1.0.0")); !errors.Is(err, ErrVersionMismatch) {
		t.Fatal(err)
	}
	if err := v.Validate(ArchiveName("1.0.0", "linux", "amd64"), archive, sums); !errors.Is(err, ErrWrongAsset) {
		t.Fatal(err)
	}
	for _, c := range [][3]string{{"1.2.0", "linux", "amd64"}, {"v1.2.0-beta.1", "windows", "arm64"}, {"0.0.1-snapshot+abc", "darwin", "arm64"}} {
		if got, want := ArchiveName(c[0], c[1], c[2]), updatetest.ArchiveName(c[0], c[1], c[2]); got != want {
			t.Errorf("ArchiveName %q, updatetest %q", got, want)
		}
	}
}

func TestValidatorChain(t *testing.T) {
	v := &Validator{}
	if got := v.GetValidationAssetName("tally_1.0.0_linux_amd64.tar.gz"); got != ChecksumsFile {
		t.Fatal(got)
	}
	if got := v.GetValidationAssetName(ChecksumsFile); got != SignatureFile {
		t.Fatal(got)
	}
	if !v.MustContinueValidation(ChecksumsFile) || v.MustContinueValidation(SignatureFile) {
		t.Fatal("chain must be archive -> checksums.txt -> checksums.txt.minisig")
	}
}

func TestTrustedPublicKeys(t *testing.T) {
	ks, err := TrustedPublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile(filepath.Join("..", "..", "release", "minisign.pub"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := ParsePublicKeys(string(committed))
	if err != nil || len(want) != 1 {
		t.Fatalf("release/minisign.pub: %v %v", want, err)
	}
	if len(ks) != 1 || !ks[0].Equal(want[0]) {
		t.Fatalf("embedded keys %v, want release/minisign.pub", ks)
	}

	// Rotation: the ldflag adds keys; duplicates collapse.
	extra := updatetest.NewKey(t)
	old := TrustedKeys
	t.Cleanup(func() { TrustedKeys = old })
	TrustedKeys = extra.PublicLine() + "," + want[0].String()
	ks, err = TrustedPublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(ks) != 2 || !ks[1].Equal(extra.Public) {
		t.Fatalf("got %d keys", len(ks))
	}
	TrustedKeys = "not-a-key"
	if _, err := TrustedPublicKeys(); err == nil {
		t.Fatal("bad TrustedKeys must fail")
	}
}

func TestParsePublicKeys(t *testing.T) {
	a, b := updatetest.NewKey(t), updatetest.NewKey(t)
	file, _ := a.Public.MarshalText()
	text := string(file) + "\r\n" + b.PublicLine() + " , \n\n"
	ks, err := ParsePublicKeys(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(ks) != 2 || !ks[0].Equal(a.Public) || !ks[1].Equal(b.Public) {
		t.Fatalf("%v", ks)
	}
	if ks, err := ParsePublicKeys(""); err != nil || len(ks) != 0 {
		t.Fatal(ks, err)
	}
	if got := KeyID(a.Public.ID()); len(got) != 16 || strings.ToUpper(got) != got {
		t.Fatal(got)
	}
}

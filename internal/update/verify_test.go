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

	"tally/internal/update/updatetest"
)

func TestVerifyArchive(t *testing.T) {
	a, b := updatetest.NewKey(t), updatetest.NewKey(t)
	archive := []byte("archive bytes")
	name := "tally_1.1.0_linux_amd64.tar.gz"
	sums := []byte(fmt.Sprintf("%x  %s\n%x  other.zip\n", sha256.Sum256(archive), name, sha256.Sum256(nil)))
	sig := a.Sign(sums)

	cases := []struct {
		name    string
		keys    []minisign.PublicKey
		archive []byte
		sums    []byte
		sig     []byte
		want    error
	}{
		{"valid", keys(a), archive, sums, sig, nil},
		{"rotation: second trusted key", keys(b, a), archive, sums, sig, nil},
		{"untrusted key", keys(b), archive, sums, sig, ErrUntrustedKey},
		{"unsigned", keys(a), archive, sums, nil, ErrUnsigned},
		{"no checksums", keys(a), archive, nil, sig, ErrUnsigned},
		{"tampered checksums", keys(a), archive, append(append([]byte(nil), sums...), "x"...), sig, ErrBadSignature},
		{"garbage signature", keys(a), archive, sums, []byte("untrusted comment: x\nnot base64\n"), ErrBadSignature},
		{"tampered archive", keys(a), []byte("archive bytez"), sums, sig, ErrChecksumMismatch},
		{"no trusted keys", nil, archive, sums, sig, ErrNoTrustedKeys},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := VerifyArchive(c.keys, name, c.archive, c.sums, c.sig)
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
	// "*name" (binary mode marker) and CRLF line endings are accepted.
	crlf := []byte(fmt.Sprintf("%x *%s\r\n", sha256.Sum256(archive), name))
	if err := VerifyChecksum(name, archive, crlf); err != nil {
		t.Fatal(err)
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

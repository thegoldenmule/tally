package update

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"aead.dev/minisign"
	selfupdate "github.com/creativeprojects/go-selfupdate"
)

// Release file names (PLAN.md §12.2).
const (
	// ChecksumsFile lists "<sha256>  <file>" for every archive of a release.
	ChecksumsFile = "checksums.txt"
	// SignatureFile is the minisign signature of [ChecksumsFile].
	SignatureFile = ChecksumsFile + ".minisig"
)

// Verification errors. Every refusal wraps [ErrVerification].
var (
	// ErrVerification matches every refused update.
	ErrVerification = errors.New("update: verification failed")
	// ErrUnsigned: the release has no checksums.txt.minisig (or no checksums.txt).
	ErrUnsigned = fmt.Errorf("%w: release is not signed", ErrVerification)
	// ErrUntrustedKey: the signature was made by a key this binary does not trust.
	ErrUntrustedKey = fmt.Errorf("%w: signed by an untrusted key", ErrVerification)
	// ErrBadSignature: the signature does not match checksums.txt.
	ErrBadSignature = fmt.Errorf("%w: bad signature over %s", ErrVerification, ChecksumsFile)
	// ErrVersionMismatch: the signed trusted comment, the release tag and the
	// archive name do not all name the same version (a replayed or relabelled
	// release).
	ErrVersionMismatch = fmt.Errorf("%w: the signature does not cover this version", ErrVerification)
	// ErrWrongAsset: the archive is not tally_<version>_<os>_<arch>.<ext>.
	ErrWrongAsset = fmt.Errorf("%w: unexpected archive name", ErrVerification)
	// ErrChecksumMissing: checksums.txt has no line for the archive.
	ErrChecksumMissing = fmt.Errorf("%w: archive is not listed in %s", ErrVerification, ChecksumsFile)
	// ErrChecksumMismatch: the archive's SHA-256 differs from checksums.txt.
	ErrChecksumMismatch = fmt.Errorf("%w: archive SHA-256 does not match %s", ErrVerification, ChecksumsFile)
)

// TrustedComment is the minisign trusted comment of a release's
// checksums.txt.minisig: "tally <version>" (the .goreleaser.yaml signs step
// passes `-t "tally {{ .Version }}"`). The trusted comment is covered by the
// signature, so it binds the signed checksums to one version: an old signed
// release served under a newer tag is refused.
func TrustedComment(version string) string { return "tally " + strings.TrimPrefix(version, "v") }

// ArchiveName is the GoReleaser archive of version for goos/goarch:
// tally_<version>_<os>_<arch>.tar.gz, or .zip on Windows.
func ArchiveName(version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("tally_%s_%s_%s%s", strings.TrimPrefix(version, "v"), goos, goarch, ext)
}

// VerifySignature checks that sig is a valid minisign signature over
// checksums by one of keys (signature and trusted comment). The signature's
// key id selects the key; a signature from any other key is refused with
// [ErrUntrustedKey]. It returns the verified trusted comment.
func VerifySignature(keys []minisign.PublicKey, checksums, sig []byte) (string, error) {
	if len(keys) == 0 {
		return "", ErrNoTrustedKeys
	}
	if len(bytes.TrimSpace(sig)) == 0 {
		return "", ErrUnsigned
	}
	var s minisign.Signature
	if err := s.UnmarshalText(sig); err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	for _, k := range keys {
		if k.ID() != s.KeyID {
			continue
		}
		if minisign.Verify(k, checksums, sig) {
			return s.TrustedComment, nil
		}
		return "", fmt.Errorf("%w (key %s)", ErrBadSignature, KeyID(k.ID()))
	}
	return "", fmt.Errorf("%w (key %s)", ErrUntrustedKey, KeyID(s.KeyID))
}

// VerifyReleaseSignature is [VerifySignature] plus the version binding: the
// trusted comment must be exactly [TrustedComment](version).
func VerifyReleaseSignature(keys []minisign.PublicKey, version string, checksums, sig []byte) error {
	tc, err := VerifySignature(keys, checksums, sig)
	if err != nil {
		return err
	}
	if version == "" || tc != TrustedComment(version) {
		return fmt.Errorf("%w (signed %q, release %q)", ErrVersionMismatch, tc, version)
	}
	return nil
}

// VerifyChecksum checks archive against its line in checksums (GoReleaser
// format: "<hex sha256>  <name>", one per line; a leading "*" on the name
// is accepted). The name must match exactly.
func VerifyChecksum(name string, archive, checksums []byte) error {
	want, ok := lookupChecksum(name, checksums)
	if !ok {
		return fmt.Errorf("%w: %q", ErrChecksumMissing, name)
	}
	got := sha256.Sum256(archive)
	wantB, err := hex.DecodeString(want)
	if err != nil || len(wantB) != sha256.Size {
		return fmt.Errorf("%w: malformed checksum for %q", ErrChecksumMismatch, name)
	}
	if subtle.ConstantTimeCompare(got[:], wantB) != 1 {
		return fmt.Errorf("%w: %q", ErrChecksumMismatch, name)
	}
	return nil
}

// VerifyArchive is the whole check for one archive of version for
// goos/goarch: the name, the minisign signature over checksums.txt with
// its version-bound trusted comment, then the archive's SHA-256.
func VerifyArchive(keys []minisign.PublicKey, version, goos, goarch, name string, archive, checksums, sig []byte) error {
	if name != ArchiveName(version, goos, goarch) {
		return fmt.Errorf("%w: %q, want %q", ErrWrongAsset, name, ArchiveName(version, goos, goarch))
	}
	if len(checksums) == 0 {
		return ErrUnsigned
	}
	if err := VerifyReleaseSignature(keys, version, checksums, sig); err != nil {
		return err
	}
	return VerifyChecksum(name, archive, checksums)
}

func lookupChecksum(name string, checksums []byte) (string, bool) {
	for _, line := range strings.Split(strings.ReplaceAll(string(checksums), "\r\n", "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if strings.TrimPrefix(f[1], "*") == name {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

// Validator is the go-selfupdate validator of tally releases (PLAN.md
// §12.2). go-selfupdate runs it as a chain before it writes anything: the
// archive is checked against checksums.txt, and checksums.txt against
// checksums.txt.minisig. Both links must pass, so an unsigned release (no
// .minisig), a signature by an untrusted key, a tampered checksums.txt and a
// tampered archive are all refused.
//
// The chain is bound to one version: [Validator.Expect] sets the version,
// OS and arch of the release being installed, the archive must be
// [ArchiveName] of them, and the trusted comment must be
// [TrustedComment](version). Without an expectation every file is refused.
type Validator struct {
	// Keys are the trusted public keys.
	Keys []minisign.PublicKey

	mu               sync.Mutex
	version, os, arc string
}

var (
	_ selfupdate.Validator          = (*Validator)(nil)
	_ selfupdate.RecursiveValidator = (*Validator)(nil)
)

// Expect binds the validator to the release about to be installed.
func (v *Validator) Expect(version, goos, goarch string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.version, v.os, v.arc = version, goos, goarch
}

// Validate implements selfupdate.Validator. For checksums.txt, release is
// its content and asset the signature; for an archive, release is the
// archive and asset the content of checksums.txt.
func (v *Validator) Validate(filename string, release, asset []byte) error {
	v.mu.Lock()
	version, goos, goarch := v.version, v.os, v.arc
	v.mu.Unlock()
	if version == "" {
		return fmt.Errorf("%w: no expected version", ErrVersionMismatch)
	}
	if filename == ChecksumsFile {
		return VerifyReleaseSignature(v.Keys, version, release, asset)
	}
	if want := ArchiveName(version, goos, goarch); filename != want {
		return fmt.Errorf("%w: %q, want %q", ErrWrongAsset, filename, want)
	}
	return VerifyChecksum(filename, release, asset)
}

// GetValidationAssetName implements selfupdate.Validator.
func (v *Validator) GetValidationAssetName(releaseFilename string) string {
	if releaseFilename == ChecksumsFile {
		return SignatureFile
	}
	return ChecksumsFile
}

// MustContinueValidation implements selfupdate.RecursiveValidator: the
// checksums file must itself be validated by its signature.
func (v *Validator) MustContinueValidation(filename string) bool {
	return filename == ChecksumsFile
}

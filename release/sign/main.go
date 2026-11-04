// Command sign signs a release's checksums.txt with the minisign secret key
// at -key and writes checksums.txt.minisig (PLAN.md §12.2, §12.4). The
// release workflow runs it in its own job, which holds the key and nothing
// else (docs/RELEASING.md):
//
//	sign -key "$KEY_FILE" -version 1.2.0 -prev-tag v1.1.0 -prev-keys prev.pub -m checksums.txt -x checksums.txt.minisig
//
// It signs in-process with aead.dev/minisign (the library the updater
// verifies with), so no minisign binary is needed. The trusted comment is
// always "tally <version>" (update.TrustedComment): the updater refuses a
// signature whose comment does not name the release's version, so an old
// signed release cannot be replayed under a newer tag.
//
// It refuses to sign:
//   - with a key whose public half the binaries do not trust (every
//     release/*.pub plus $TALLY_EXTRA_TRUSTED_KEYS);
//   - a file that is not exactly the checksums.txt of -version: one
//     "<sha256>  tally_<version>_<os>_<arch>.<ext>" line per release target
//     and nothing else (package release/internal/manifest).
//
// It warns (and still signs) when the key is not in the release/*.pub of
// -prev-tag: binaries built from that tag would refuse this release, which
// is only right after a planned rotation (PLAN.md §12.2). -prev-keys names
// a file holding that tag's release/*.pub (the release workflow writes it
// with git before the key exists, so no subprocess runs while the key is in
// memory); without it the signer asks git itself. It checks the
// signature after writing it. It never prints key material. With
// -snapshot=true it does nothing (the .goreleaser.yaml signs step, which
// the release workflow skips, passes it for snapshot builds).
//
// The key is in this process's memory, so it links only the standard
// library, aead.dev/minisign (and its golang.org/x/crypto) and the
// stdlib-only packages tally/release and release/internal/manifest; it
// deliberately does not import github.com/thegoldenmule/tally/internal/update and its dependency
// tree. TestMatchesUpdater keeps the duplicated helpers in step with it.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/release"
	"github.com/thegoldenmule/tally/release/internal/manifest"
)

func main() {
	snapshot := flag.Bool("snapshot", false, "do nothing (GoReleaser snapshot build)")
	keyFile := flag.String("key", "", "minisign secret key file (unencrypted, or encrypted with $MINISIGN_PASSWORD)")
	version := flag.String("version", "", "release version (the trusted comment is \"tally <version>\")")
	prevTag := flag.String("prev-tag", "", "previous release tag; warn if its release/*.pub does not trust the key")
	prevKeysFile := flag.String("prev-keys", "", "file with the -prev-tag's release/*.pub contents (default: read them with git)")
	msg := flag.String("m", "", "checksums.txt to sign")
	out := flag.String("x", "", "signature file to write (default <file>.minisig)")
	flag.Parse()
	if *snapshot {
		fmt.Fprintln(os.Stderr, "sign: snapshot build, not signing")
		return
	}
	prevKeys := pubKeysAt(gitPubKeys)
	if *prevKeysFile != "" {
		prevKeys = filePubKeys(*prevKeysFile)
	}
	if err := run(*keyFile, *msg, *out, *version, *prevTag, prevKeys, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

// pubKeysAt returns the public keys committed under release/ at a git tag.
type pubKeysAt func(tag string) ([]minisign.PublicKey, error)

func run(keyFile, msg, out, version, prevTag string, prevKeys pubKeysAt, warn io.Writer) error {
	if keyFile == "" {
		return fmt.Errorf("no secret key: pass -key")
	}
	if msg == "" {
		return fmt.Errorf("-m is required")
	}
	if version == "" {
		return fmt.Errorf("-version is required (the release version, e.g. 1.2.0)")
	}
	if err := manifest.CheckVersion(version); err != nil {
		return err
	}
	if out == "" {
		out = msg + ".minisig"
	}
	// Check what is to be signed before the key is even read.
	data, err := os.ReadFile(msg)
	if err != nil {
		return err
	}
	if _, err := manifest.Check(data, version); err != nil {
		return fmt.Errorf("refusing to sign %s: %w", msg, err)
	}

	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return fmt.Errorf("read secret key: %w", err)
	}
	var priv minisign.PrivateKey
	if minisign.IsEncrypted(raw) {
		pw := os.Getenv("MINISIGN_PASSWORD")
		if pw == "" {
			return fmt.Errorf("the secret key is encrypted: set MINISIGN_PASSWORD or use a key made with -W")
		}
		if priv, err = minisign.DecryptKey(pw, raw); err != nil {
			return fmt.Errorf("decrypt secret key: %w", err)
		}
	} else if err := priv.UnmarshalText(raw); err != nil {
		return fmt.Errorf("parse secret key: %w", err)
	}
	pub, ok := priv.Public().(minisign.PublicKey)
	if !ok {
		return fmt.Errorf("unexpected public key type")
	}
	id := keyID(pub.ID())

	keys, err := trustedPublicKeys()
	if err != nil {
		return err
	}
	extra, err := parsePublicKeys(os.Getenv("TALLY_EXTRA_TRUSTED_KEYS"))
	if err != nil {
		return err
	}
	if !trustedKey(append(keys, extra...), pub) {
		return fmt.Errorf("key %s is not trusted by the binaries: add its public key to release/ (rotation, PLAN.md §12.2)", id)
	}
	if prevTag != "" && prevKeys != nil {
		prev, err := prevKeys(prevTag)
		switch {
		case err != nil:
			fmt.Fprintf(warn, "sign: warning: could not read release/*.pub at %s (%v); cannot check that its binaries trust key %s\n", prevTag, err, id)
		case !trustedKey(prev, pub):
			fmt.Fprintf(warn, "sign: warning: key %s is not in release/*.pub at %s: binaries of that release will refuse this update. That is only right after a planned rotation (PLAN.md §12.2).\n", id, prevTag)
		}
	}

	// Pre-hashed (BLAKE2b) signature, the default format of minisign 0.10+.
	r := minisign.NewReader(bytes.NewReader(data))
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	sig := r.SignWithComments(priv, trustedComment(version), "signature from tally release key "+id)
	if err := selfCheck(pub, version, data, sig); err != nil {
		return fmt.Errorf("self-check: %w", err)
	}
	if err := os.WriteFile(out, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(warn, "sign: %s signed with key %s for tally %s\n", msg, id, strings.TrimPrefix(version, "v"))
	return nil
}

// selfCheck is update.VerifyReleaseSignature for one key: the signature
// verifies and its trusted comment names version.
func selfCheck(pub minisign.PublicKey, version string, data, sig []byte) error {
	var s minisign.Signature
	if err := s.UnmarshalText(sig); err != nil {
		return err
	}
	if s.KeyID != pub.ID() || !minisign.Verify(pub, data, sig) {
		return fmt.Errorf("signature does not verify")
	}
	if s.TrustedComment != trustedComment(version) {
		return fmt.Errorf("trusted comment %q, want %q", s.TrustedComment, trustedComment(version))
	}
	return nil
}

// trustedComment is update.TrustedComment.
func trustedComment(version string) string { return "tally " + strings.TrimPrefix(version, "v") }

// keyID is update.KeyID.
func keyID(id uint64) string { return fmt.Sprintf("%016X", id) }

// trustedPublicKeys is update.TrustedPublicKeys without the ldflag keys:
// every embedded release/*.pub.
func trustedPublicKeys() ([]minisign.PublicKey, error) {
	var all []minisign.PublicKey
	for _, f := range release.PublicKeyFiles() {
		ks, err := parsePublicKeys(string(f))
		if err != nil {
			return nil, err
		}
		all = append(all, ks...)
	}
	return all, nil
}

// parsePublicKeys is update.ParsePublicKeys: whole .pub files and bare
// base64 key lines, separated by new lines, commas or spaces.
func parsePublicKeys(text string) ([]minisign.PublicKey, error) {
	var out []minisign.PublicKey
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "untrusted comment:") {
			continue
		}
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			var k minisign.PublicKey
			if err := k.UnmarshalText([]byte(tok)); err != nil {
				return nil, fmt.Errorf("trusted key %q: %w", tok, err)
			}
			out = append(out, k)
		}
	}
	return out, nil
}

// filePubKeys reads a previous tag's public keys from a file (whole .pub
// files concatenated) instead of asking git.
func filePubKeys(path string) pubKeysAt {
	return func(string) ([]minisign.PublicKey, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return parsePublicKeys(string(b))
	}
}

// gitPubKeys reads release/*.pub at tag with git.
func gitPubKeys(tag string) ([]minisign.PublicKey, error) {
	ls, err := exec.Command("git", "ls-tree", "--name-only", tag, "release/").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", tag, err)
	}
	var keys []minisign.PublicKey
	for _, f := range strings.Fields(string(ls)) {
		if path.Ext(f) != ".pub" {
			continue
		}
		b, err := exec.Command("git", "show", tag+":"+f).Output()
		if err != nil {
			return nil, fmt.Errorf("git show %s:%s: %w", tag, f, err)
		}
		ks, err := parsePublicKeys(string(b))
		if err != nil {
			return nil, err
		}
		keys = append(keys, ks...)
	}
	return keys, nil
}

func trustedKey(keys []minisign.PublicKey, k minisign.PublicKey) bool {
	for _, t := range keys {
		if t.Equal(k) {
			return true
		}
	}
	return false
}

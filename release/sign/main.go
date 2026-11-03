// Command sign is GoReleaser's minisign step (PLAN.md §12.4): it signs
// checksums.txt with the secret key at -key and writes checksums.txt.minisig.
//
//	go run ./release/sign -snapshot=false -key "$MINISIGN_KEY_FILE" -version 1.2.0 -prev-tag v1.1.0 -m checksums.txt -x checksums.txt.minisig
//
// It signs in-process with aead.dev/minisign (the library the updater
// verifies with), so the release job needs no minisign binary. The trusted
// comment is always "tally <version>" (update.TrustedComment): the updater
// refuses a signature whose comment does not name the release's version, so
// an old signed release cannot be replayed under a newer tag.
//
// It refuses to sign with a key whose public half the binaries do not trust
// (every release/*.pub plus $TALLY_EXTRA_TRUSTED_KEYS). It warns (and still
// signs) when the key is not in the release/*.pub of -prev-tag: binaries
// built from that tag would refuse this release, which is only right after
// a planned rotation (PLAN.md §12.2). It checks the signature after writing
// it. With -snapshot=true it does nothing: snapshots are not signed. It
// never prints key material.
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

	"tally/internal/update"
)

func main() {
	snapshot := flag.Bool("snapshot", false, "do nothing (GoReleaser snapshot build)")
	keyFile := flag.String("key", "", "minisign secret key file (unencrypted, or encrypted with $MINISIGN_PASSWORD)")
	version := flag.String("version", "", "release version (the trusted comment is \"tally <version>\")")
	prevTag := flag.String("prev-tag", "", "previous release tag; warn if its release/*.pub does not trust the key")
	msg := flag.String("m", "", "file to sign")
	out := flag.String("x", "", "signature file to write (default <file>.minisig)")
	flag.Parse()
	if *snapshot {
		fmt.Fprintln(os.Stderr, "sign: snapshot build, not signing")
		return
	}
	if err := run(*keyFile, *msg, *out, *version, *prevTag, gitPubKeys, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

// pubKeysAt returns the public keys committed under release/ at a git tag.
type pubKeysAt func(tag string) ([]minisign.PublicKey, error)

func run(keyFile, msg, out, version, prevTag string, prevKeys pubKeysAt, warn io.Writer) error {
	if keyFile == "" {
		return fmt.Errorf("no secret key: set MINISIGN_KEY_FILE")
	}
	if msg == "" {
		return fmt.Errorf("-m is required")
	}
	if version == "" || strings.ContainsAny(version, " \t\r\n") {
		return fmt.Errorf("-version is required (the release version, e.g. 1.2.0)")
	}
	if out == "" {
		out = msg + ".minisig"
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
	id := update.KeyID(pub.ID())

	keys, err := update.TrustedPublicKeys()
	if err != nil {
		return err
	}
	extra, err := update.ParsePublicKeys(os.Getenv("TALLY_EXTRA_TRUSTED_KEYS"))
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

	data, err := os.ReadFile(msg)
	if err != nil {
		return err
	}
	// Pre-hashed (BLAKE2b) signature, the default format of minisign 0.10+.
	r := minisign.NewReader(bytes.NewReader(data))
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	sig := r.SignWithComments(priv, update.TrustedComment(version), "signature from tally release key "+id)
	if err := update.VerifyReleaseSignature([]minisign.PublicKey{pub}, version, data, sig); err != nil {
		return fmt.Errorf("self-check: %w", err)
	}
	if err := os.WriteFile(out, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(warn, "sign: %s signed with key %s for tally %s\n", msg, id, strings.TrimPrefix(version, "v"))
	return nil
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
		ks, err := update.ParsePublicKeys(string(b))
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

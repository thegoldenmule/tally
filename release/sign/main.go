// Command sign is GoReleaser's minisign step (PLAN.md §12.4): it signs
// checksums.txt with the secret key at -key and writes checksums.txt.minisig.
//
//	go run ./release/sign -snapshot=false -key "$MINISIGN_KEY_FILE" -m checksums.txt -x checksums.txt.minisig -t "tally 1.2.0"
//
// It signs in-process with aead.dev/minisign (the library the updater
// verifies with), so the release job needs no minisign binary. It refuses
// to sign with a key whose public half the binaries do not trust (every
// release/*.pub plus $TALLY_EXTRA_TRUSTED_KEYS), and checks the signature
// after writing it. With -snapshot=true it does nothing: snapshots are not
// signed. It never prints key material.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"

	"aead.dev/minisign"

	"tally/internal/update"
)

func main() {
	snapshot := flag.Bool("snapshot", false, "do nothing (GoReleaser snapshot build)")
	keyFile := flag.String("key", "", "minisign secret key file (unencrypted, or encrypted with $MINISIGN_PASSWORD)")
	msg := flag.String("m", "", "file to sign")
	out := flag.String("x", "", "signature file to write (default <file>.minisig)")
	trusted := flag.String("t", "", "trusted comment")
	flag.Parse()
	if *snapshot {
		fmt.Fprintln(os.Stderr, "sign: snapshot build, not signing")
		return
	}
	if err := run(*keyFile, *msg, *out, *trusted); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func run(keyFile, msg, out, trusted string) error {
	if keyFile == "" {
		return fmt.Errorf("no secret key: set MINISIGN_KEY_FILE")
	}
	if msg == "" {
		return fmt.Errorf("-m is required")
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

	keys, err := update.TrustedPublicKeys()
	if err != nil {
		return err
	}
	extra, err := update.ParsePublicKeys(os.Getenv("TALLY_EXTRA_TRUSTED_KEYS"))
	if err != nil {
		return err
	}
	if !trustedKey(append(keys, extra...), pub) {
		return fmt.Errorf("key %s is not trusted by the binaries: add its public key to release/ (rotation, PLAN.md §12.2)", update.KeyID(pub.ID()))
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
	sig := r.SignWithComments(priv, trusted, "signature from tally release key "+update.KeyID(pub.ID()))
	if err := update.VerifySignature([]minisign.PublicKey{pub}, data, sig); err != nil {
		return fmt.Errorf("self-check: %w", err)
	}
	if err := os.WriteFile(out, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "sign: %s signed with key %s\n", msg, update.KeyID(pub.ID()))
	return nil
}

func trustedKey(keys []minisign.PublicKey, k minisign.PublicKey) bool {
	for _, t := range keys {
		if t.Equal(k) {
			return true
		}
	}
	return false
}

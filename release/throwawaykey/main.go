// Command throwawaykey generates a fresh minisign key pair for the release
// workflow's dry run (docs/RELEASING.md), so the sign and verify jobs can be
// exercised on pull requests without the real release key:
//
//	throwawaykey -o "$RUNNER_TEMP/minisign.key"
//
// It writes the unencrypted secret key to -o (mode 0600; an existing file is
// never overwritten) and prints the public key line on stdout, which the dry
// run passes to the signer and the verifier as $TALLY_EXTRA_TRUSTED_KEYS.
// The key is never committed or trusted by any shipped binary.
package main

import (
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"

	"aead.dev/minisign"
)

func main() {
	out := flag.String("o", "", "secret key file to create")
	flag.Parse()
	if err := run(*out, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "throwawaykey:", err)
		os.Exit(1)
	}
}

func run(path string, stdout io.Writer) error {
	if path == "" {
		return fmt.Errorf("-o is required")
	}
	pub, priv, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	raw, err := priv.MarshalText()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, pub.String())
	return err
}

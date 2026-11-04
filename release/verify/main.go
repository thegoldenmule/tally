// Command verify checks a built and signed release directory the way every
// installed tally will before an update (PLAN.md §12.2), so the release
// workflow publishes nothing that installs would refuse (docs/RELEASING.md):
//
//	verify -version 1.2.0 -dir dist
//
// The directory must hold checksums.txt, checksums.txt.minisig and one
// archive per release target. checksums.txt must list exactly those
// archives (release/internal/manifest); the signature must come from a key
// in release/*.pub (plus $TALLY_EXTRA_TRUSTED_KEYS, which only the
// workflow's dry run sets) with the trusted comment "tally <version>"; and
// every archive must match its checksum. The checks are internal/update's
// own (update.VerifyArchive).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/release/internal/manifest"
)

func main() {
	version := flag.String("version", "", "release version, e.g. 1.2.0")
	dir := flag.String("dir", "dist", "release directory")
	flag.Parse()
	if err := run(*dir, *version, os.Getenv("TALLY_EXTRA_TRUSTED_KEYS"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		os.Exit(1)
	}
}

func run(dir, version, extraKeys string, out io.Writer) error {
	keys, err := update.TrustedPublicKeys()
	if err != nil {
		return err
	}
	extra, err := update.ParsePublicKeys(extraKeys)
	if err != nil {
		return err
	}
	keys = append(keys, extra...)

	checksums, err := os.ReadFile(filepath.Join(dir, update.ChecksumsFile))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(filepath.Join(dir, update.SignatureFile))
	if err != nil {
		return err
	}
	if _, err := manifest.Check(checksums, version); err != nil {
		return err
	}
	for _, t := range manifest.Targets {
		name := manifest.ArchiveName(version, t.OS, t.Arch)
		archive, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if err := update.VerifyArchive(keys, version, t.OS, t.Arch, name, archive, checksums, sig); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	var s minisign.Signature
	if err := s.UnmarshalText(sig); err != nil {
		return err
	}
	fmt.Fprintf(out, "verify: tally %s: %d archives match checksums.txt, signed by trusted key %s\n",
		strings.TrimPrefix(version, "v"), len(manifest.Targets), update.KeyID(s.KeyID))
	return nil
}

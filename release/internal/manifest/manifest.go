// Package manifest describes what a tally release consists of: one archive
// per target in [Targets], named by [ArchiveName], listed in checksums.txt.
//
// The release signer (release/sign) refuses to sign a checksums.txt that is
// not exactly that list for the version being signed, and the release
// verifier (release/verify) checks the same before anything is published. A
// compromised build step therefore cannot get the release key to sign a
// file that names other versions, extra assets or anything but checksums.
//
// The package uses only the standard library, so the signer, which holds
// the secret key, links no third-party code through it.
package manifest

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Target is one GOOS/GOARCH pair that every release ships.
type Target struct {
	OS, Arch string
}

// Targets are the release targets of .goreleaser.yaml (PLAN.md §12.4);
// TestTargetsMatchGoreleaser keeps them in sync.
var Targets = []Target{
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

// ArchiveName is the archive of version for goos/goarch:
// tally_<version>_<os>_<arch>.tar.gz, or .zip on Windows. It matches
// update.ArchiveName (TestArchiveNameMatchesUpdater).
func ArchiveName(version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("tally_%s_%s_%s%s", strings.TrimPrefix(version, "v"), goos, goarch, ext)
}

// CheckVersion refuses a version that cannot name a release: empty, or
// containing white space or a path separator.
func CheckVersion(version string) error {
	if version == "" || strings.ContainsAny(version, " \t\r\n/\\") {
		return fmt.Errorf("bad release version %q (want e.g. 1.2.0)", version)
	}
	return nil
}

// Check parses checksums (GoReleaser format, "<sha256 hex>  <file>" per
// line) and returns the SHA-256 of each archive by file name. It fails
// unless the file lists exactly one archive per target of version, each
// with a well-formed lower-case SHA-256, and nothing else.
func Check(checksums []byte, version string) (map[string]string, error) {
	if err := CheckVersion(version); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, t := range Targets {
		want[ArchiveName(version, t.OS, t.Arch)] = true
	}
	got := map[string]string{}
	for i, line := range strings.Split(string(bytes.TrimSuffix(checksums, []byte("\n"))), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok || len(sum) != 64 || strings.ToLower(sum) != sum || strings.ContainsAny(name, " \t\r") {
			return nil, fmt.Errorf("checksums.txt line %d is not \"<sha256>  <file>\": %q", i+1, line)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("checksums.txt line %d: %w", i+1, err)
		}
		if !want[name] {
			return nil, fmt.Errorf("checksums.txt lists %q, which is not a tally %s archive", name, strings.TrimPrefix(version, "v"))
		}
		if _, dup := got[name]; dup {
			return nil, fmt.Errorf("checksums.txt lists %q twice", name)
		}
		got[name] = sum
	}
	var missing []string
	for name := range want {
		if _, ok := got[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("checksums.txt does not list %s", strings.Join(missing, ", "))
	}
	return got, nil
}

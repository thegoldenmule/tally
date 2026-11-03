// Package release holds the release-signing material that is committed to
// the repository (PLAN.md §12.2): the minisign public keys that every tally
// binary trusts. Only public keys live here; secret keys never enter the
// repository.
//
// Every *.pub file in this directory is embedded and trusted. To rotate the
// signing key, add the new public key as another .pub file, ship one release
// that trusts both keys and is signed with the old one, then sign later
// releases with the new key only and remove the old file.
package release

import (
	"embed"
	"io/fs"
	"slices"
)

//go:embed *.pub
var keys embed.FS

// PublicKeyFiles returns the contents of every embedded *.pub file (minisign
// public key files: an untrusted comment line and a base64 key line), sorted
// by file name.
func PublicKeyFiles() [][]byte {
	names, err := fs.Glob(keys, "*.pub")
	if err != nil {
		panic(err) // the pattern is constant and valid
	}
	slices.Sort(names)
	out := make([][]byte, 0, len(names))
	for _, n := range names {
		b, err := keys.ReadFile(n)
		if err != nil {
			panic(err) // embedded files are always readable
		}
		out = append(out, b)
	}
	return out
}

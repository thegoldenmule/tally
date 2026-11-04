package update

import (
	"errors"
	"fmt"
	"strings"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/release"
)

// TrustedKeys lists extra trusted minisign public keys, injected at build
// time with -ldflags "-X github.com/thegoldenmule/tally/internal/update.TrustedKeys=..." (PLAN.md
// §12.4). It holds base64 key lines (the second line of a .pub file)
// separated by commas or white space. The keys in release/*.pub are always
// trusted in addition; this variable carries rotation keys that are not
// committed as files.
var TrustedKeys = ""

// ErrNoTrustedKeys means the binary trusts no signing key, so no update can
// be verified.
var ErrNoTrustedKeys = errors.New("update: no trusted minisign public keys")

// ParsePublicKeys parses minisign public keys from text: whole .pub files
// (an "untrusted comment:" line followed by a key line) and bare base64 key
// lines, separated by new lines, commas or spaces. Empty input yields no keys.
func ParsePublicKeys(text string) ([]minisign.PublicKey, error) {
	var out []minisign.PublicKey
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "untrusted comment:") {
			continue
		}
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			var k minisign.PublicKey
			if err := k.UnmarshalText([]byte(tok)); err != nil {
				return nil, fmt.Errorf("update: trusted key %q: %w", tok, err)
			}
			out = append(out, k)
		}
	}
	return out, nil
}

// TrustedPublicKeys returns the keys this binary trusts: every embedded
// release/*.pub file plus [TrustedKeys], without duplicates.
func TrustedPublicKeys() ([]minisign.PublicKey, error) {
	var all []minisign.PublicKey
	for _, f := range release.PublicKeyFiles() {
		ks, err := ParsePublicKeys(string(f))
		if err != nil {
			return nil, err
		}
		all = append(all, ks...)
	}
	extra, err := ParsePublicKeys(TrustedKeys)
	if err != nil {
		return nil, err
	}
	return dedupeKeys(append(all, extra...)), nil
}

func dedupeKeys(ks []minisign.PublicKey) []minisign.PublicKey {
	out := ks[:0:0]
	for _, k := range ks {
		dup := false
		for _, o := range out {
			if o.Equal(k) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, k)
		}
	}
	return out
}

// KeyID formats a key id the way minisign prints it (upper-case hex).
func KeyID(id uint64) string { return fmt.Sprintf("%016X", id) }

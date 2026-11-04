package git_test

import (
	"strings"
	"testing"

	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
)

// FuzzParseLog feeds arbitrary bytes to ParseLog: no panic, malformed
// records are counted, and every commit carries a valid sha.
func FuzzParseLog(f *testing.F) {
	sha := strings.Repeat("a", 40)
	rec := "/tally-commit\x00" + sha + "\x002026-11-03T10:00:00Z\x002026-11-03T10:00:01+01:00\x00Me@Example.com\x00subject\x00\nfile.go\x00dir/b.go\x00"
	f.Add([]byte(rec))
	f.Add([]byte(rec + rec))
	f.Add([]byte("/tally-commit\x00" + sha + "\x00bad\x00bad\x00e\x00s\x00"))
	f.Add([]byte("/tally-commit\x00short"))
	f.Add([]byte("\x00\x00\x00/tally-commit\x00\x00/tally-commit\x00"))
	f.Add([]byte("\n/tally-commit\x00" + strings.Repeat("f", 64) + "\x002026-11-03T10:00:00Z\x002026-11-03T10:00:00Z\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		commits, malformed := gitsrc.ParseLog("repo", data)
		if malformed < 0 {
			t.Fatal("negative malformed")
		}
		for _, c := range commits {
			if len(c.SHA) != 40 && len(c.SHA) != 64 {
				t.Fatalf("bad sha %q", c.SHA)
			}
			if c.FilesChanged == nil {
				t.Fatal("FilesChanged nil")
			}
		}
	})
}

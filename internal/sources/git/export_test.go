package git

import (
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func (b *MainRootBackfill) SetLookup(f func(string) string, timeout time.Duration) {
	b.lookup, b.timeout = f, timeout
}

// SetParseLog replaces the log parser for a test and returns the restore
// function.
func SetParseLog(f func(repoID string, out []byte) ([]model.Commit, int)) func() {
	old := parseLog
	parseLog = f
	return func() { parseLog = old }
}

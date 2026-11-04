package git

import "github.com/thegoldenmule/tally/internal/model"

// SetParseLog replaces the log parser for a test and returns the restore
// function.
func SetParseLog(f func(repoID string, out []byte) ([]model.Commit, int)) func() {
	old := parseLog
	parseLog = f
	return func() { parseLog = old }
}

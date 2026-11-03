package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// MaxErrorLogBytes caps logs/hook-errors.log. When a write would grow the
// file past it, the file is rotated to hook-errors.log.1 (replacing the
// previous one), so the hook's logs never exceed twice this size.
const MaxErrorLogBytes = 1 << 20

// errorLine is one JSON line of hook-errors.log. It never carries payload
// content: only the event name, the session id and the error text.
type errorLine struct {
	At        time.Time `json:"at"`
	Event     string    `json:"event,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	Error     string    `json:"error"`
}

// logError appends one line to path, rotating at [MaxErrorLogBytes]. It is
// best effort: failures are ignored, because the hook has nowhere else to
// report them.
func logError(path string, l errorLine) {
	if path == "" {
		return
	}
	b, err := json.Marshal(l)
	if err != nil {
		return
	}
	b = append(b, '\n')
	if fi, err := os.Stat(path); err == nil && fi.Size()+int64(len(b)) > MaxErrorLogBytes {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
			return
		}
		if f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
			return
		}
	}
	_, _ = f.Write(b)
	_ = f.Close()
}

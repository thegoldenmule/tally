// Package logging is the daemon's structured log (PLAN.md §10.7): log/slog
// in JSON, written to a size-rotated file (5 files of 5 MB), with a
// redaction step that every record passes through.
//
// Never log calendar URLs, tokens, prompt text or commands. The redaction
// helper ([Redact], wired in as the handler's ReplaceAttr) enforces this
// twice: by attribute key (any key whose words include token, secret,
// cookie, prompt, command, url, …) and by value (bearer credentials, 256-bit
// hex secrets and URL paths and queries are scrubbed from every string,
// including the message). Maps, structs and slices are marshaled to JSON and
// redacted the same way (keys and strings), so an http.Header cannot leak an
// Authorization value. Code should still not try: redaction is the backstop,
// not the policy.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// Rotation limits (PLAN.md §10.7: 5 × 5 MB): the live file plus Backups
// rotated files, each at most MaxFileBytes.
const (
	MaxFileBytes = 5 << 20
	Backups      = 4
)

// Options configure [New].
type Options struct {
	// Level is the minimum level (default Info).
	Level slog.Leveler
	// Also, when set, receives a copy of every (redacted) record, for example
	// stderr when the daemon runs in a terminal.
	Also io.Writer
}

// New opens the rotating log at path (creating its directory) and returns a
// JSON logger whose records are redacted. Close the returned closer on exit.
func New(path string, o Options) (*slog.Logger, io.Closer, error) {
	w, err := NewRotatingWriter(path, MaxFileBytes, Backups)
	if err != nil {
		return nil, nil, err
	}
	var out io.Writer = w
	if o.Also != nil {
		out = io.MultiWriter(w, o.Also)
	}
	return NewLogger(out, o.Level), w, nil
}

// NewLogger returns a redacting JSON logger writing to w.
func NewLogger(w io.Writer, level slog.Leveler) *slog.Logger {
	if level == nil {
		level = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: ReplaceAttr}))
}

// RotatingWriter is an io.WriteCloser that rotates path to path.1 … path.N
// when a write would grow it beyond the limit. It is safe for concurrent use.
type RotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	backups  int
	f        *os.File
	size     int64
	// RotateErrors counts rotations that failed (logging carried on in the
	// live file). Read it only while no writes are in flight (tests).
	RotateErrors int
}

// NewRotatingWriter opens (appending) path, keeping at most backups rotated
// files of at most maxBytes each.
func NewRotatingWriter(path string, maxBytes int64, backups int) (*RotatingWriter, error) {
	if maxBytes <= 0 || backups < 0 {
		return nil, errors.New("logging: invalid rotation limits")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	w := &RotatingWriter{path: path, maxBytes: maxBytes, backups: backups}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, fi.Size()
	return nil
}

// Write implements io.Writer. A single write larger than the limit is
// written whole into a fresh file.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// rotate closes the file before renaming it (Windows cannot rename open
// files). A failed rename (for example another process holding a rotated
// file open on Windows) never kills logging: the live file is reopened for
// appending and rotation is retried on a later write.
func (w *RotatingWriter) rotate() error {
	_ = w.f.Close()
	w.f = nil
	name := func(i int) string { return fmt.Sprintf("%s.%d", w.path, i) }
	var renameErr error
	if w.backups == 0 {
		renameErr = os.Remove(w.path)
	} else {
		_ = os.Remove(name(w.backups))
		for i := w.backups - 1; i >= 1 && renameErr == nil; i-- {
			if err := os.Rename(name(i), name(i+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
				renameErr = err
			}
		}
		if renameErr == nil {
			renameErr = os.Rename(w.path, name(1))
		}
	}
	if err := w.open(); err != nil {
		return errors.Join(renameErr, err)
	}
	if renameErr != nil {
		w.RotateErrors++
	}
	return nil
}

// Close closes the current file.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

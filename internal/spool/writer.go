package spool

// Writer side of the spool (WP A, PLAN.md §4.3 step 5). The reader is WP B's.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// File and directory modes of the spool. Records hold prompts and commands,
// so they are private to the user.
const (
	DirMode  fs.FileMode = 0o700
	FileMode fs.FileMode = 0o600
)

// Marshal encodes r as one compact JSON line (no HTML escaping, trailing
// newline), the on-disk form of a spool file.
func Marshal(r *Record) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, fmt.Errorf("spool: encode %s: %w", r.ID, err)
	}
	return buf.Bytes(), nil
}

// Write stores r atomically under spoolDir (<data>/spool): it writes
// tmp/<id>.json (created exclusively, mode [FileMode]) and renames it to
// incoming/<id>.json. The rename is atomic within one volume on every OS, so
// the ingester never sees a partial file. There is no fsync (PLAN.md §4.3).
// Missing directories are created on demand, so the common path costs one
// create, one write and one rename. It returns the incoming path.
func Write(spoolDir string, r *Record) (string, error) {
	data, err := Marshal(r)
	if err != nil {
		return "", err
	}
	name := Filename(r.ID)
	tmp := filepath.Join(spoolDir, TmpDir, name)
	dst := filepath.Join(spoolDir, IncomingDir, name)

	if err := writeExclusive(tmp, data); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(tmp), DirMode); err != nil {
			return "", fmt.Errorf("spool: %w", err)
		}
		if err := writeExclusive(tmp, data); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	if err := renameRetry(tmp, dst); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dst), DirMode); err != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("spool: %w", err)
		}
		err = renameRetry(tmp, dst)
		if err != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("spool: %w", err)
		}
	} else if err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("spool: %w", err)
	}
	return dst, nil
}

// renameRetry renames src to dst. On Windows an antivirus scanner or the
// search indexer can hold a just-written file open for a moment and make
// the rename fail with a sharing violation, so it retries briefly there
// (at most about 75 ms, well inside the hook budget). A missing directory
// is returned at once so the caller can create it.
func renameRetry(src, dst string) error {
	err := os.Rename(src, dst)
	if runtime.GOOS != "windows" {
		return err
	}
	for i := 1; err != nil && !errors.Is(err, fs.ErrNotExist) && i <= 5; i++ {
		time.Sleep(time.Duration(i) * 5 * time.Millisecond)
		err = os.Rename(src, dst)
	}
	return err
}

func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, FileMode)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("spool: write %s: %w", path, werr)
	}
	return nil
}

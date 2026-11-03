package runtime

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// EnsureDirs creates the data directory and its fixed subdirectories (bin,
// backups, spool/{tmp,incoming,quarantine}, exports, logs) with mode 0700.
// Existing directories are left as they are.
func EnsureDirs(p Paths) error {
	for _, d := range []string{p.DataDir, filepath.Dir(p.Bin), p.Backups, p.Spool, p.SpoolTmp, p.SpoolIncoming, p.SpoolQuarantine, p.Exports, p.Logs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("runtime: create %s: %w", d, err)
		}
	}
	return nil
}

// WriteFileAtomic writes data to a temporary file next to path and renames
// it into place, so readers see the old or the new content, never a partial
// file. The file gets mode perm (on Windows only the read-only bit applies).
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil && goruntime.GOOS != "windows" {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// WriteDaemonInfo writes daemon.json (temp then rename, mode 0600).
func WriteDaemonInfo(p Paths, info DaemonInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	if err := WriteFileAtomic(p.DaemonJSON, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("runtime: write daemon.json: %w", err)
	}
	return nil
}

// RemoveDaemonInfo deletes daemon.json if it still names pid, so a daemon
// that is shutting down never removes its successor's file.
func RemoveDaemonInfo(p Paths, pid int) error {
	b, err := os.ReadFile(p.DaemonJSON)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var info DaemonInfo
	if json.Unmarshal(b, &info) == nil && info.PID != pid {
		return nil
	}
	if err := os.Remove(p.DaemonJSON); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// TokenBytes is the size of the auth token secret (256 bits).
const TokenBytes = 32

// ErrNoToken means auth.token does not exist (tally is not installed and no
// daemon has run with this data directory yet).
var ErrNoToken = errors.New("runtime: auth.token does not exist")

// ReadToken reads the hex-encoded 256-bit secret from auth.token. It returns
// [ErrNoToken] if the file is missing and an error if it is malformed. The
// token is never logged.
func ReadToken(p Paths) (string, error) {
	b, err := os.ReadFile(p.AuthToken)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNoToken
	}
	if err != nil {
		return "", fmt.Errorf("runtime: read auth.token: %w", err)
	}
	tok := strings.TrimSpace(string(b))
	if raw, err := hex.DecodeString(tok); err != nil || len(raw) != TokenBytes {
		return "", errors.New("runtime: auth.token is malformed (expected 64 hex characters); delete it and run `tally restart`")
	}
	return tok, nil
}

// LoadOrCreateToken returns the auth token, creating auth.token (mode 0600)
// with a fresh random secret if it does not exist. The secret is stable:
// an existing file is never replaced, so cookies and CLI access survive
// restarts and updates (PLAN.md §10.5). Creation is atomic and safe against a
// concurrent creator (install and a lazily spawned daemon): the first writer
// wins and everyone reads its value. On Unix the mode of an existing file is
// tightened to 0600.
func LoadOrCreateToken(p Paths) (string, error) {
	tok, err := ReadToken(p)
	if err == nil {
		if goruntime.GOOS != "windows" {
			if fi, statErr := os.Stat(p.AuthToken); statErr == nil && fi.Mode().Perm()&0o077 != 0 {
				_ = os.Chmod(p.AuthToken, 0o600)
			}
		}
		return tok, nil
	}
	if !errors.Is(err, ErrNoToken) {
		return "", err
	}
	raw := make([]byte, TokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok = hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(p.AuthToken), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(p.AuthToken), ".auth.token.tmp-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.WriteString(tok + "\n")
	if cerr := f.Chmod(0o600); cerr != nil && goruntime.GOOS != "windows" && werr == nil {
		werr = cerr
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}
	// Link fails if auth.token appeared meanwhile; then the other writer won.
	if err := os.Link(tmp, p.AuthToken); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("runtime: create auth.token: %w", err)
	}
	return ReadToken(p)
}

// TokenEqual compares two tokens in constant time.
func TokenEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

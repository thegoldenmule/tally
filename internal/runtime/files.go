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

// WriteDaemonInfo writes daemon.json (temp then rename, mode 0600). When
// info.ProcStart is empty and info.PID is this process, it is filled in.
func WriteDaemonInfo(p Paths, info DaemonInfo) error {
	if info.ProcStart == "" && info.PID == os.Getpid() {
		info.ProcStart, _ = ProcessIdentity(info.PID)
	}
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
	return readSecret(p.AuthToken, ErrNoToken)
}

func readSecret(path string, missing error) (string, error) {
	name := filepath.Base(path)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", missing
	}
	if err != nil {
		return "", fmt.Errorf("runtime: read %s: %w", name, err)
	}
	tok := strings.TrimSpace(string(b))
	if raw, err := hex.DecodeString(tok); err != nil || len(raw) != TokenBytes {
		return "", fmt.Errorf("runtime: %s is malformed (expected 64 hex characters); delete it and run `tally restart`", name)
	}
	return tok, nil
}

// errNoSessionKey means session.key does not exist yet.
var errNoSessionKey = errors.New("runtime: session.key does not exist")

// LoadOrCreateSessionKey returns the browser-session key (session.key,
// 0600, 256-bit hex), creating it if needed. Like auth.token it is stable
// across restarts, so browser sessions survive them; unlike auth.token it is
// rotated by [RotateSessionKey] (`tally open --sign-out-all`).
func LoadOrCreateSessionKey(p Paths) (string, error) {
	return loadOrCreateSecret(p.SessionKey, errNoSessionKey)
}

// RotateSessionKey replaces session.key with a fresh secret and returns it.
// Every existing browser session cookie stops working.
func RotateSessionKey(p Paths) (string, error) {
	key, err := newSecret()
	if err != nil {
		return "", err
	}
	if err := WriteFileAtomic(p.SessionKey, []byte(key+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("runtime: rotate session.key: %w", err)
	}
	return key, nil
}

func newSecret() (string, error) {
	raw := make([]byte, TokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// LoadOrCreateToken returns the auth token, creating auth.token (mode 0600)
// with a fresh random secret if it does not exist. The secret is stable:
// an existing file is never replaced, so cookies and CLI access survive
// restarts and updates (PLAN.md §10.5). Creation is atomic and safe against a
// concurrent creator (install and a lazily spawned daemon): the first writer
// wins and everyone reads its value. On Unix the mode of an existing file is
// tightened to 0600.
func LoadOrCreateToken(p Paths) (string, error) {
	return loadOrCreateSecret(p.AuthToken, ErrNoToken)
}

func loadOrCreateSecret(path string, missing error) (string, error) {
	tok, err := readSecret(path, missing)
	if err == nil {
		if goruntime.GOOS != "windows" {
			if fi, statErr := os.Stat(path); statErr == nil && fi.Mode().Perm()&0o077 != 0 {
				_ = os.Chmod(path, 0o600)
			}
		}
		return tok, nil
	}
	if !errors.Is(err, missing) {
		return "", err
	}
	tok, err = newSecret()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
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
	// Link fails if the file appeared meanwhile; then the other writer won.
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("runtime: create %s: %w", filepath.Base(path), err)
	}
	return readSecret(path, missing)
}

// TokenEqual compares two tokens in constant time.
func TokenEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

package calendar

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
)

// ErrSecretNotFound is returned by [SecretStore.Get] for an unknown reference.
var ErrSecretNotFound = errors.New("calendar: secret not found")

const (
	keyringService = "tally"
	// chunkSize keeps every keyring entry far below the ~2.5 KB limit of the
	// Windows credential store.
	chunkSize = 1800
	// SecretsFileName is the headless-Linux fallback inside the data directory.
	SecretsFileName = "secrets.json"
)

// SecretStore keeps calendar secrets (ICS URLs, CalDAV credentials) in the OS
// keyring (go-keyring). Long values are split into chunks so they fit the
// Windows limit. When no keyring is usable (headless Linux without Secret
// Service) it falls back to <data>/secrets.json with mode 0600; [SecretStore.Warning]
// then returns a message for `doctor` and Settings → Sources.
type SecretStore struct {
	dir string

	mu sync.Mutex
}

// fallbackOS is the OS the "no keyring backend" classification uses; tests set it.
var fallbackOS = runtime.GOOS

// noBackend reports whether err means there is no usable keyring backend, the
// only case in which secrets may go to the plaintext file. Only headless Linux
// (no Secret Service / D-Bus) is eligible: on macOS and Windows a keyring error
// (locked keychain, denied access) is a real failure, and writing secrets to a
// plaintext file instead would be a silent downgrade. Not-found, oversize and
// malformed-entry errors never qualify.
func noBackend(err error) bool {
	if err == nil || errors.Is(err, keyring.ErrNotFound) || errors.Is(err, keyring.ErrSetDataTooBig) || errors.Is(err, errMalformed) {
		return false
	}
	return errors.Is(err, keyring.ErrUnsupportedPlatform) || fallbackOS == "linux"
}

var errMalformed = errors.New("calendar: malformed keyring entry")

// NewSecretStore returns a store whose fallback file lives in dataDir.
func NewSecretStore(dataDir string) *SecretStore { return &SecretStore{dir: dataDir} }

// SecretRef is the keyring key for a source: "calendar/<source id>".
func SecretRef(sourceID string) string { return "calendar/" + sourceID }

func (s *SecretStore) path() string { return filepath.Join(s.dir, SecretsFileName) }

// Set stores value under ref. It uses the file only when no keyring backend
// is available (see noBackend); every other keyring error is returned.
func (s *SecretStore) Set(ref, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := keyringSet(ref, value)
	switch {
	case err == nil:
		// A value written earlier to the file must not shadow the new one.
		return s.fileDelete(ref)
	case noBackend(err):
		return s.fileSet(ref, value)
	}
	return fmt.Errorf("calendar: keyring: %w", err)
}

// Get returns the value stored under ref, or [ErrSecretNotFound]. A keyring
// failure other than "no backend" is returned and is not sticky.
func (s *SecretStore) Get(ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, err := keyringGet(ref)
	switch {
	case err == nil:
		return v, nil
	case errors.Is(err, keyring.ErrNotFound), noBackend(err):
		return s.fileGet(ref)
	}
	return "", fmt.Errorf("calendar: keyring: %w", err)
}

// Delete removes ref from the keyring and the fallback file. Deleting an
// unknown reference is not an error.
func (s *SecretStore) Delete(ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kerr := keyringDelete(ref)
	if kerr != nil && (errors.Is(kerr, keyring.ErrNotFound) || noBackend(kerr)) {
		kerr = nil
	}
	return errors.Join(kerr, s.fileDelete(ref))
}

// Warning is non-empty when secrets are stored in the plain 0600 file instead
// of a keyring. doctor and Settings → Sources show it.
func (s *SecretStore) Warning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SecretsWarning(s.dir)
}

// SecretsWarning reports whether dataDir holds a non-empty secrets.json, which
// means a keyring was unavailable; it is for callers (doctor, the API) that
// have no [SecretStore]. It returns "" when the file is absent or empty.
func SecretsWarning(dataDir string) string {
	p := filepath.Join(dataDir, SecretsFileName)
	m, err := readSecretsFile(p)
	if err != nil || len(m) == 0 {
		return ""
	}
	return fileWarning(p)
}

func fileWarning(path string) string {
	return "No OS keyring is available, so calendar secrets are stored unencrypted in " + path +
		" (mode 0600). Anyone who can read your files can read your calendar links."
}

// --- keyring with chunking ---

func keyringSet(ref, value string) error {
	prev := chunkCount(ref) // remember old chunks so a shorter value leaves no litter
	if len(value) <= chunkSize {
		if err := keyring.Set(keyringService, ref, "v:"+value); err != nil {
			return err
		}
		deleteChunks(ref, 0, prev)
		return nil
	}
	n := 0
	for off := 0; off < len(value); {
		end := min(off+chunkSize, len(value))
		for end < len(value) && !utf8.RuneStart(value[end]) {
			end-- // never split a multi-byte rune across chunks
		}
		if err := keyring.Set(keyringService, chunkKey(ref, n), value[off:end]); err != nil {
			return err
		}
		off = end
		n++
	}
	if err := keyring.Set(keyringService, ref, "n:"+strconv.Itoa(n)); err != nil {
		return err
	}
	deleteChunks(ref, n, prev)
	return nil
}

func chunkKey(ref string, i int) string { return fmt.Sprintf("%s#%d", ref, i) }

func chunkCount(ref string) int {
	head, err := keyring.Get(keyringService, ref)
	if err != nil {
		return 0
	}
	if rest, ok := strings.CutPrefix(head, "n:"); ok {
		n, _ := strconv.Atoi(rest)
		return n
	}
	return 0
}

func deleteChunks(ref string, from, to int) {
	for i := from; i < to; i++ {
		_ = keyring.Delete(keyringService, chunkKey(ref, i))
	}
}

func keyringGet(ref string) (string, error) {
	head, err := keyring.Get(keyringService, ref)
	if err != nil {
		return "", err
	}
	if v, ok := strings.CutPrefix(head, "v:"); ok {
		return v, nil
	}
	rest, ok := strings.CutPrefix(head, "n:")
	if !ok {
		return "", fmt.Errorf("%w: %q", errMalformed, ref)
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return "", fmt.Errorf("%w: %q", errMalformed, ref)
	}
	var b strings.Builder
	for i := 0; i < n; i++ {
		part, err := keyring.Get(keyringService, chunkKey(ref, i))
		if err != nil {
			return "", fmt.Errorf("calendar: keyring chunk %d of %q: %w", i, ref, err)
		}
		b.WriteString(part)
	}
	return b.String(), nil
}

func keyringDelete(ref string) error {
	n := chunkCount(ref)
	err := keyring.Delete(keyringService, ref)
	deleteChunks(ref, 0, n)
	return err
}

// --- 0600 file fallback ---

func readSecretsFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("calendar: %s: %w", path, err)
	}
	return m, nil
}

func (s *SecretStore) writeFile(m map[string]string) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, SecretsFileName+".tmp*") // CreateTemp makes it 0600
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, s.path()); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (s *SecretStore) fileSet(ref, value string) error {
	m, err := readSecretsFile(s.path())
	if err != nil {
		return err
	}
	m[ref] = value
	return s.writeFile(m)
}

func (s *SecretStore) fileGet(ref string) (string, error) {
	m, err := readSecretsFile(s.path())
	if err != nil {
		return "", err
	}
	v, ok := m[ref]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

func (s *SecretStore) fileDelete(ref string) error {
	m, err := readSecretsFile(s.path())
	if err != nil {
		return err
	}
	if _, ok := m[ref]; !ok {
		return nil
	}
	delete(m, ref)
	return s.writeFile(m)
}

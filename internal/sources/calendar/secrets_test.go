package calendar

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
)

// All tests use go-keyring's in-memory mock: they never touch the OS keychain.

func TestSecretStoreKeyringRoundTripAndChunking(t *testing.T) {
	keyring.MockInit()
	s := NewSecretStore(t.TempDir())
	long := strings.Repeat("https://calendar.example.com/private/abcdef", 200) // ~8.6 KB
	for name, v := range map[string]string{"short": "https://x.example/a.ics", "long": long, "empty": ""} {
		ref := SecretRef(name)
		if err := s.Set(ref, v); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ref)
		if err != nil || got != v {
			t.Fatalf("%s: got %d bytes, err %v", name, len(got), err)
		}
	}
	// A long secret is split: no single keyring entry may exceed the Windows limit.
	if n := chunkCount(SecretRef("long")); n < 4 {
		t.Fatalf("expected the long secret in several chunks, got %d", n)
	}
	for i := 0; i < chunkCount(SecretRef("long")); i++ {
		part, err := keyring.Get(keyringService, chunkKey(SecretRef("long"), i))
		if err != nil || len(part) > 2500 {
			t.Fatalf("chunk %d: %d bytes, %v", i, len(part), err)
		}
	}
	// Overwriting with a short value leaves no chunks behind.
	if err := s.Set(SecretRef("long"), "short"); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(keyringService, chunkKey(SecretRef("long"), 0)); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("stale chunk: %v", err)
	}
	if err := s.Delete(SecretRef("short")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(SecretRef("short")); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if err := s.Delete(SecretRef("never-existed")); err != nil {
		t.Fatal(err)
	}
	if w := s.Warning(); w != "" {
		t.Fatalf("keyring in use but warning %q", w)
	}
}

func TestSecretStoreFileFallbackWhenNoKeyring(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	fallbackOS = "linux"
	t.Cleanup(func() { fallbackOS = runtime.GOOS })
	dir := t.TempDir()
	s := NewSecretStore(dir)
	if err := s.Set(SecretRef("a"), "https://x.example/secret.ics"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(SecretRef("a"))
	if err != nil || got != "https://x.example/secret.ics" {
		t.Fatalf("%q %v", got, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dir, SecretsFileName))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("secrets.json: %v %v", st, err)
		}
	}
	w := s.Warning()
	if !strings.Contains(w, SecretsFileName) || strings.Contains(w, "x.example") {
		t.Fatalf("warning %q", w)
	}
	// A different process (doctor) sees the file and warns without a store.
	if SecretsWarning(dir) == "" {
		t.Fatal("SecretsWarning is empty although secrets.json has entries")
	}
	if err := s.Delete(SecretRef("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(SecretRef("a")); !errors.Is(err, ErrSecretNotFound) {
		t.Fatal(err)
	}
	if SecretsWarning(dir) != "" {
		t.Fatal("empty secrets.json must not warn")
	}
	if SecretsWarning(t.TempDir()) != "" {
		t.Fatal("no file, no warning")
	}
}

func TestSecretStoreFileValueDoesNotShadowKeyring(t *testing.T) {
	dir := t.TempDir()
	fallbackOS = "linux"
	t.Cleanup(func() { fallbackOS = runtime.GOOS })
	keyring.MockInitWithError(errors.New("down"))
	if err := NewSecretStore(dir).Set("calendar/x", "old"); err != nil {
		t.Fatal(err)
	}
	keyring.MockInit() // the keyring works now
	s := NewSecretStore(dir)
	if v, err := s.Get("calendar/x"); err != nil || v != "old" {
		t.Fatalf("migration read: %q %v", v, err)
	}
	if err := s.Set("calendar/x", "new"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get("calendar/x"); v != "new" {
		t.Fatalf("got %q", v)
	}
	if SecretsWarning(dir) != "" {
		t.Fatal("the file entry should be gone after the keyring write")
	}
}

func TestSecretStoreNeverDowngradesToPlaintext(t *testing.T) {
	// On macOS and Windows a keyring error is a real failure, not "no backend".
	fallbackOS = "darwin"
	t.Cleanup(func() { fallbackOS = runtime.GOOS })
	keyring.MockInitWithError(errors.New("keychain locked"))
	dir := t.TempDir()
	s := NewSecretStore(dir)
	if err := s.Set(SecretRef("a"), "https://x.example/secret.ics"); err == nil {
		t.Fatal("Set must fail instead of writing plaintext")
	}
	if _, err := os.Stat(filepath.Join(dir, SecretsFileName)); err == nil {
		t.Fatal("secrets.json was written")
	}
	if _, err := s.Get(SecretRef("a")); err == nil || errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("Get error %v", err)
	}
	// Failures are not sticky: once the keyring works, secrets go back to it.
	keyring.MockInit()
	if err := s.Set(SecretRef("a"), "v"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get(SecretRef("a")); err != nil || v != "v" {
		t.Fatalf("%q %v", v, err)
	}
	// A malformed entry is an error, and does not make the store use the file.
	if err := keyring.Set(keyringService, SecretRef("bad"), "garbage"); err != nil {
		t.Fatal(err)
	}
	fallbackOS = "linux"
	if _, err := s.Get(SecretRef("bad")); !errors.Is(err, errMalformed) {
		t.Fatalf("malformed: %v", err)
	}
	if err := s.Set(SecretRef("b"), "kept in keyring"); err != nil {
		t.Fatal(err)
	}
	if SecretsWarning(dir) != "" {
		t.Fatal("a malformed entry flipped the store to the file")
	}
}

func TestSecretChunkingKeepsRunesWhole(t *testing.T) {
	keyring.MockInit()
	s := NewSecretStore(t.TempDir())
	v := "https://exämple.com/" + strings.Repeat("é日本語🙂", 700) // multi-byte, > several chunks
	if err := s.Set(SecretRef("u"), v); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < chunkCount(SecretRef("u")); i++ {
		part, err := keyring.Get(keyringService, chunkKey(SecretRef("u"), i))
		if err != nil || !utf8.ValidString(part) {
			t.Fatalf("chunk %d invalid UTF-8 (%v)", i, err)
		}
	}
	if got, err := s.Get(SecretRef("u")); err != nil || got != v {
		t.Fatalf("round trip failed: %v", err)
	}
}

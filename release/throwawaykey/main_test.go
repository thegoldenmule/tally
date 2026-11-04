package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aead.dev/minisign"
)

func TestThrowawayKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minisign.key")
	var out bytes.Buffer
	if err := run(path, &out); err != nil {
		t.Fatal(err)
	}
	var pub minisign.PublicKey
	if err := pub.UnmarshalText([]byte(strings.TrimSpace(out.String()))); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), raw) {
		t.Fatal("secret key printed")
	}
	var priv minisign.PrivateKey
	if err := priv.UnmarshalText(raw); err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(priv.Public()) {
		t.Fatal("printed public key does not match the secret key")
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v %v", fi.Mode(), err)
		}
	}

	if err := run(path, &out); err == nil {
		t.Fatal("existing key file overwritten")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Fatal("existing key file changed")
	}
	if err := run("", &out); err == nil {
		t.Fatal("missing -o accepted")
	}
}

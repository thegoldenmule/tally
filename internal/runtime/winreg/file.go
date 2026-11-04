package winreg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// File is a registry kept in one JSON file, for dry-run installs and
// lifecycle tests: it behaves like [Memory] but survives across processes,
// so a test can read back what `tally install` wrote. It never touches the
// real registry and works on every OS.
type File struct {
	// Path is the JSON file (created on the first write).
	Path string
	mu   sync.Mutex
}

type fileDoc map[string]map[string]fileValue

type fileValue struct {
	Value  string `json:"value"`
	Expand bool   `json:"expand,omitempty"`
}

// Open implements [Opener].
func (f *File) Open(path string) (Key, error) { return &fileKey{f: f, path: path}, nil }

func (f *File) load() (fileDoc, error) {
	doc := fileDoc{}
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return nil, err
	}
	return doc, json.Unmarshal(b, &doc)
}

func (f *File) save(doc fileDoc) error {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(f.Path, b, 0o600)
}

type fileKey struct {
	f    *File
	path string
}

func (k *fileKey) GetString(name string) (string, bool, error) {
	k.f.mu.Lock()
	defer k.f.mu.Unlock()
	doc, err := k.f.load()
	if err != nil {
		return "", false, err
	}
	v, ok := doc[k.path][name]
	if !ok {
		return "", false, ErrNotExist
	}
	return v.Value, v.Expand, nil
}

func (k *fileKey) SetString(name, value string, expand bool) error {
	k.f.mu.Lock()
	defer k.f.mu.Unlock()
	doc, err := k.f.load()
	if err != nil {
		return err
	}
	if doc[k.path] == nil {
		doc[k.path] = map[string]fileValue{}
	}
	doc[k.path][name] = fileValue{value, expand}
	return k.f.save(doc)
}

func (k *fileKey) DeleteValue(name string) error {
	k.f.mu.Lock()
	defer k.f.mu.Unlock()
	doc, err := k.f.load()
	if err != nil {
		return err
	}
	if _, ok := doc[k.path][name]; !ok {
		return nil
	}
	delete(doc[k.path], name)
	return k.f.save(doc)
}

func (k *fileKey) Close() error { return nil }

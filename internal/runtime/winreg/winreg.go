// Package winreg is the small slice of the Windows registry that tally
// writes under HKEY_CURRENT_USER (no admin rights): the Run key for
// autostart and the user Path in HKCU\Environment (PLAN.md §10.3).
//
// Everything goes through [Key], so tests use [Memory] and never touch the
// real registry. The real implementation exists only on Windows.
package winreg

import (
	"errors"
	"sort"
	"sync"
)

// Registry paths under HKEY_CURRENT_USER.
const (
	RunKeyPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	EnvironmentPath = `Environment`
)

// ErrNotExist means the value does not exist.
var ErrNotExist = errors.New("winreg: value does not exist")

// ErrUnsupported is returned by [OpenCurrentUser] outside Windows.
var ErrUnsupported = errors.New("winreg: the registry exists only on Windows")

// Key is an open registry key.
type Key interface {
	// GetString returns a REG_SZ or REG_EXPAND_SZ value; expand reports
	// REG_EXPAND_SZ. A missing value returns [ErrNotExist].
	GetString(name string) (value string, expand bool, err error)
	// SetString writes a REG_SZ (or REG_EXPAND_SZ when expand) value.
	SetString(name, value string, expand bool) error
	// DeleteValue removes a value; a missing value is not an error.
	DeleteValue(name string) error
	// Close releases the key.
	Close() error
}

// Opener opens (creating if needed) a key under HKEY_CURRENT_USER.
type Opener func(path string) (Key, error)

// Memory is an in-memory registry for tests: an [Opener] over a map of keys.
type Memory struct {
	mu   sync.Mutex
	keys map[string]map[string]memValue
}

type memValue struct {
	v      string
	expand bool
}

// NewMemory returns an empty in-memory registry.
func NewMemory() *Memory { return &Memory{keys: map[string]map[string]memValue{}} }

// Open implements [Opener].
func (m *Memory) Open(path string) (Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys[path] == nil {
		m.keys[path] = map[string]memValue{}
	}
	return &memKey{m: m, path: path}, nil
}

// Values returns the value names of the key at path, sorted.
func (m *Memory) Values(path string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for n := range m.keys[path] {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

type memKey struct {
	m    *Memory
	path string
}

func (k *memKey) GetString(name string) (string, bool, error) {
	k.m.mu.Lock()
	defer k.m.mu.Unlock()
	v, ok := k.m.keys[k.path][name]
	if !ok {
		return "", false, ErrNotExist
	}
	return v.v, v.expand, nil
}

func (k *memKey) SetString(name, value string, expand bool) error {
	k.m.mu.Lock()
	defer k.m.mu.Unlock()
	k.m.keys[k.path][name] = memValue{value, expand}
	return nil
}

func (k *memKey) DeleteValue(name string) error {
	k.m.mu.Lock()
	defer k.m.mu.Unlock()
	delete(k.m.keys[k.path], name)
	return nil
}

func (k *memKey) Close() error { return nil }

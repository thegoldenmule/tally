//go:build windows

package winreg

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// OpenCurrentUser opens (creating if needed) HKEY_CURRENT_USER\path for
// reading and writing.
func OpenCurrentUser(path string) (Key, error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	return realKey{k}, nil
}

type realKey struct{ k registry.Key }

func (r realKey) GetString(name string) (string, bool, error) {
	v, typ, err := r.k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, ErrNotExist
	}
	if err != nil {
		return "", false, err
	}
	return v, typ == registry.EXPAND_SZ, nil
}

func (r realKey) SetString(name, value string, expand bool) error {
	if expand {
		return r.k.SetExpandStringValue(name, value)
	}
	return r.k.SetStringValue(name, value)
}

func (r realKey) DeleteValue(name string) error {
	err := r.k.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

func (r realKey) Close() error { return r.k.Close() }

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
)

// BroadcastEnvironmentChange sends WM_SETTINGCHANGE("Environment") to every
// top-level window, so Explorer and new shells pick up a changed user Path
// without a logoff. It waits at most 2 s.
func BroadcastEnvironmentChange() error {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	env, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	var result uintptr
	r, _, callErr := procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0,
		uintptr(unsafe.Pointer(env)), smtoAbortIfHung, 2000, uintptr(unsafe.Pointer(&result)))
	if r == 0 {
		return callErr
	}
	return nil
}

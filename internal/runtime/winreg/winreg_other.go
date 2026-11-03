//go:build !windows

package winreg

// OpenCurrentUser returns [ErrUnsupported] outside Windows.
func OpenCurrentUser(string) (Key, error) { return nil, ErrUnsupported }

// BroadcastEnvironmentChange is a no-op outside Windows.
func BroadcastEnvironmentChange() error { return nil }

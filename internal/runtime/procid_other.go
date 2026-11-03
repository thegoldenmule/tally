//go:build !darwin && !linux && !windows

package runtime

import "errors"

// ProcessIdentity is not available on this OS; callers fall back to other
// proof (a health answer, the lock).
func ProcessIdentity(int) (string, error) {
	return "", errors.New("runtime: process identity is not supported on this OS")
}

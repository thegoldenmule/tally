//go:build windows

package server

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// isAddrInUse reports whether the preferred port is unavailable in a way
// that a random port fixes:
//   - WSAEADDRINUSE (10048): the port is taken (syscall.EADDRINUSE is a
//     different, invented value on Windows);
//   - WSAEACCES (10013): the port is in an excluded port range (Hyper-V,
//     WSL and Docker reserve ranges with `netsh int ipv4 add
//     excludedportrange`), which binding 127.0.0.1:0 avoids.
func isAddrInUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, syscall.EADDRINUSE) ||
		errors.Is(err, windows.WSAEACCES)
}

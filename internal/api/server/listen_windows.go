//go:build windows

package server

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// isAddrInUse matches WSAEADDRINUSE (10048), which is what Windows returns
// for a taken port; syscall.EADDRINUSE is a different, invented value there.
func isAddrInUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, syscall.EADDRINUSE)
}

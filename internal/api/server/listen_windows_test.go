//go:build windows

package server

import (
	"net"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestFallbackErrorsWindows(t *testing.T) {
	wrap := func(e error) error {
		return &net.OpError{Op: "listen", Net: "tcp4", Err: os.NewSyscallError("bind", e)}
	}
	if !isAddrInUse(wrap(windows.WSAEADDRINUSE)) || !isAddrInUse(wrap(windows.WSAEACCES)) {
		t.Fatal("in use / excluded port range must fall back")
	}
	if isAddrInUse(wrap(windows.WSAEADDRNOTAVAIL)) || isAddrInUse(wrap(windows.WSAEINVAL)) {
		t.Fatal("other errors must stay fatal")
	}
}

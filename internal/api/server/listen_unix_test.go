//go:build !windows

package server

import (
	"net"
	"os"
	"syscall"
	"testing"
)

func TestFallbackErrorsUnix(t *testing.T) {
	wrap := func(e error) error {
		return &net.OpError{Op: "listen", Net: "tcp4", Err: os.NewSyscallError("bind", e)}
	}
	if !isAddrInUse(wrap(syscall.EADDRINUSE)) {
		t.Fatal("in use must fall back")
	}
	if isAddrInUse(wrap(syscall.EACCES)) || isAddrInUse(wrap(syscall.EADDRNOTAVAIL)) {
		t.Fatal("other errors must stay fatal (EACCES only falls back on Windows)")
	}
}

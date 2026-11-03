package cmd

import (
	"net"
	"testing"
)

func TestListenLoopbackFallsBackWhenPortBusy(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port

	ln, err := listenLoopback(port)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := ln.Addr().(*net.TCPAddr)
	if got.Port == port {
		t.Fatalf("expected fallback to a different port, got %d", got.Port)
	}
	if !got.IP.IsLoopback() {
		t.Fatalf("listener not on loopback: %v", got.IP)
	}
}

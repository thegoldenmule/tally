package egress

import (
	"context"
	"net"
)

// SetTestNetwork replaces name resolution and the dial of vetted addresses
// for tests in this directory (including package egress_test), so
// private-address cases need no real DNS or network. It returns a restore
// function.
func SetTestNetwork(lookup func(ctx context.Context, host string) ([]net.IPAddr, error),
	dial func(ctx context.Context, network, addr string) (net.Conn, error)) (restore func()) {
	origLookup, origDial := lookupIPAddr, dialVetted
	lookupIPAddr = lookup
	dialVetted = func(ctx context.Context, _ *net.Dialer, network, addr string) (net.Conn, error) {
		return dial(ctx, network, addr)
	}
	return func() { lookupIPAddr, dialVetted = origLookup, origDial }
}

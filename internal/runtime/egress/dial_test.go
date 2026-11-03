package egress

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAddressAllowed(t *testing.T) {
	cases := []struct {
		host, ip string
		want     bool
	}{
		{"calendar.example.com", "93.184.216.34", true},
		{"nas.local", "192.168.1.10", true}, // self-hosted CalDAV on the LAN
		{"nas.local", "10.0.0.5", true},
		{"calendar.example.com", "127.0.0.1", false}, // rebinding to the daemon
		{"calendar.example.com", "::1", false},
		{"localhost", "127.0.0.1", true},
		{"127.0.0.1", "127.0.0.1", true},
		{"metadata.example", "169.254.169.254", false},
		{"x.example", "fe80::1", false},
		{"x.example", "0.0.0.0", false},
		{"x.example", "224.0.0.1", false},
		{"x.example", "::", false},
	}
	for _, c := range cases {
		if got := AddressAllowed(c.host, net.ParseIP(c.ip)); got != c.want {
			t.Errorf("AddressAllowed(%s, %s) = %v", c.host, c.ip, got)
		}
	}
	if AddressAllowed("x", nil) {
		t.Error("nil IP allowed")
	}
}

func TestDialTimeChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	orig := lookupIPAddr
	defer func() { lookupIPAddr = orig }()
	lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "rebind.example":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		case "metadata.example":
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		}
		return orig(ctx, host)
	}

	c := New([]AllowRule{{Source: "calendar:1", Host: "rebind.example"}, {Source: "calendar:1", Host: "metadata.example"}, {Source: "test", Host: "localhost"}})
	be := blocked(t, func() error { _, err := c.Get("https://rebind.example:" + port + "/"); return err }(), ReasonAddressNotAllowed)
	if be.Host != "rebind.example" || be.Source != "calendar:1" {
		t.Fatalf("%+v", be)
	}
	blocked(t, func() error { _, err := c.Get("https://metadata.example/latest/meta-data"); return err }(), ReasonAddressNotAllowed)

	// A loopback name may reach loopback (tests and local servers).
	resp, err := c.Get("http://localhost:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// The dialer re-checks the rules even if a request slipped past RoundTrip.
	_, err = guardedDial(context.Background(), &net.Dialer{}, []AllowRule{{Host: "a.example"}}, "tcp", "b.example:443")
	blocked(t, err, ReasonHostNotAllowed)
}

func TestTransportIgnoresProxyEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("HTTP_PROXY", "http://proxy.example:3128")
	tr := New(nil).Transport.(*transport).next.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("egress transport uses a proxy")
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion < 0x0303 {
		t.Fatal("TLS 1.2 minimum not set")
	}
}

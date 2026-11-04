package egress_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// TestAddressAllowedExtraRanges (L12): "this network", broadcast and
// NAT64-mapped private or link-local targets are refused; CGNAT needs the
// same opt-in as private ranges; a NAT64-mapped public address is fine.
func TestAddressAllowedExtraRanges(t *testing.T) {
	public := egress.AllowRule{Host: "cal.example.com"}
	optIn := egress.AllowRule{Host: "cal.example.com", AllowPrivate: true}
	for ip, want := range map[string][2]bool{ // {public rule, opted-in rule}
		"0.1.2.3":                            {false, false},
		"255.255.255.255":                    {false, false},
		"100.64.0.1":                         {false, true},
		"100.127.255.254":                    {false, true},
		"64:ff9b::a9fe:a9fe":                 {false, false}, // 169.254.169.254 (metadata)
		"64:ff9b::7f00:1":                    {false, false}, // 127.0.0.1
		"64:ff9b::c0a8:101":                  {false, true},  // 192.168.1.1
		"64:ff9b:1::a00:1":                   {false, true},  // 10.0.0.1, local-use prefix
		"64:ff9b::808:808":                   {true, true},   // 8.8.8.8
		"93.184.216.34":                      {true, true},
		"2606:2800:220:1:248:1893:25c8:1946": {true, true},
	} {
		got := [2]bool{egress.AddressAllowed(public, "cal.example.com", net.ParseIP(ip)), egress.AddressAllowed(optIn, "cal.example.com", net.ParseIP(ip))}
		if got != want {
			t.Errorf("AddressAllowed(%s) = %v, want %v", ip, got, want)
		}
	}
}

// TestResponseCap (L12): a body larger than the client's cap fails with
// ErrResponseTooLarge instead of being read whole; one at the cap reads.
func TestResponseCap(t *testing.T) {
	body := strings.Repeat("x", 1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chunked" {
			w.(http.Flusher).Flush() // no Content-Length
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	rules := []egress.AllowRule{{Host: "127.0.0.1", Source: "test"}}
	for _, path := range []string{"/sized", "/chunked"} {
		c := egress.Limit(egress.New(rules), 999)
		res, err := c.Get(srv.URL + path)
		if err == nil {
			_, err = io.ReadAll(res.Body)
			res.Body.Close()
		}
		if !errors.Is(err, egress.ErrResponseTooLarge) {
			t.Fatalf("%s over the cap: %v", path, err)
		}
		c = egress.Limit(egress.New(rules), 1000)
		res, err = c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || len(b) != 1000 {
			t.Fatalf("%s at the cap: %d bytes, %v", path, len(b), err)
		}
	}
}

package egress_test

// CCR K-1: a self-hosted CalDAV server on a normal DNS name that resolves to
// a LAN address is reached only when the user opted in for that source,
// and the opt-in never extends to approved redirect hosts. No real DNS or
// network: name resolution and the dial are replaced.

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/egress"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
)

var errDialed = errors.New("test: dialed the vetted address")

// fakeNetwork resolves every name in names and records each dial; dials
// fail with errDialed (reaching the dial is what the tests check).
func fakeNetwork(t *testing.T, names map[string]string) *[]string {
	t.Helper()
	var mu sync.Mutex
	dialed := &[]string{}
	restore := egress.SetTestNetwork(
		func(_ context.Context, host string) ([]net.IPAddr, error) {
			ip, ok := names[host]
			if !ok {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
		},
		func(_ context.Context, _, addr string) (net.Conn, error) {
			mu.Lock()
			*dialed = append(*dialed, addr)
			mu.Unlock()
			return nil, errDialed
		})
	t.Cleanup(restore)
	return dialed
}

func fetchCalDAV(t *testing.T, allowPrivate bool) error {
	t.Helper()
	cfg := calendar.CalDAVSecret{URL: "https://nas.example.com/dav/", Username: "me", Password: "pw"}
	f := calendar.NewCalDAVFetcher(egress.New(calendar.Rules("s1", "nas.example.com", nil, allowPrivate)), cfg, time.Now)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := f.Fetch(ctx, calendar.WindowAt(time.Now()))
	return err
}

func TestCalDAVPrivateAddressNeedsOptIn(t *testing.T) {
	dialed := fakeNetwork(t, map[string]string{"nas.example.com": "192.168.1.20"})

	err := fetchCalDAV(t, false)
	var be *egress.BlockedError
	if !errors.As(err, &be) || be.Reason != egress.ReasonAddressNotAllowed || len(*dialed) != 0 {
		t.Fatalf("without the opt-in: err %v, dialed %v", err, *dialed)
	}

	err = fetchCalDAV(t, true)
	if errors.As(err, &be) || !errors.Is(err, errDialed) || len(*dialed) == 0 || (*dialed)[0] != "192.168.1.20:443" {
		t.Fatalf("with the opt-in: err %v, dialed %v", err, *dialed)
	}
}

// The opt-in is on the source's own host rule only: an approved redirect
// host that resolves to the LAN is still refused.
func TestApprovedHostNeverGetsAllowPrivate(t *testing.T) {
	dialed := fakeNetwork(t, map[string]string{"files.example.com": "10.0.0.7"})
	for _, r := range calendar.Rules("s1", "nas.example.com", []string{"files.example.com"}, true) {
		if r.Host != "nas.example.com" && r.AllowPrivate {
			t.Fatalf("rule %+v has AllowPrivate", r)
		}
	}
	c := egress.New(calendar.Rules("s1", "nas.example.com", []string{"files.example.com"}, true))
	_, err := c.Get("https://files.example.com/cal.ics")
	var be *egress.BlockedError
	if !errors.As(err, &be) || be.Reason != egress.ReasonAddressNotAllowed || len(*dialed) != 0 {
		t.Fatalf("approved host: err %v, dialed %v", err, *dialed)
	}
}

func TestRulesAllowPrivateFlag(t *testing.T) {
	for _, allow := range []bool{false, true} {
		rules := calendar.Rules("s1", "caldav.icloud.com", []string{"p01-caldav.icloud.com"}, allow)
		if len(rules) != 3 || rules[0].Host != "caldav.icloud.com" || rules[0].AllowPrivate != allow {
			t.Fatalf("allow=%v: %+v", allow, rules)
		}
		for _, r := range rules[1:] { // the *.icloud.com wildcard and the approved host
			if r.AllowPrivate {
				t.Fatalf("allow=%v: %+v has AllowPrivate", allow, r)
			}
		}
	}
}

package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"time"
)

// lookupIPAddr resolves host names; tests replace it.
var lookupIPAddr = net.DefaultResolver.LookupIPAddr

// baseTransport is the transport under the allowlist: like
// http.DefaultTransport, but with no proxy, TLS 1.2+, and a dialer that
// re-checks the rules and the resolved address.
func baseTransport(rules []AllowRule) *http.Transport {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy: nil, // never HTTP_PROXY/HTTPS_PROXY: a proxy is a host no rule names
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return guardedDial(ctx, d, rules, network, addr)
		},
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// guardedDial dials addr only if its host matches a rule and it resolves to
// an acceptable address, and then dials that vetted IP.
func guardedDial(ctx context.Context, d *net.Dialer, rules []AllowRule, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	src := sourceOf(rules, host)
	matched := false
	for _, r := range rules {
		if r.Matches(host) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, &BlockedError{Host: host, Source: src, Reason: ReasonHostNotAllowed}
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		addrs, err := lookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	var lastErr error
	tried := false
	for _, ip := range ips {
		if !AddressAllowed(host, ip) {
			continue
		}
		tried = true
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if !tried {
		return nil, &BlockedError{Host: host, Source: src, Reason: ReasonAddressNotAllowed}
	}
	if lastErr == nil {
		lastErr = errors.New("egress: no address to dial")
	}
	return nil, lastErr
}

// AddressAllowed reports whether egress may connect to ip for host: never
// to unspecified, link-local or multicast addresses, and to loopback only
// when host itself is loopback ([IsLoopback]).
func AddressAllowed(host string, ip net.IP) bool {
	switch {
	case ip == nil, ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsInterfaceLocalMulticast(), ip.IsMulticast():
		return false
	case ip.IsLoopback():
		return IsLoopback(host)
	}
	return true
}

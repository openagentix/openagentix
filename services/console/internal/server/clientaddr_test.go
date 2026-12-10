package server

import (
	"fmt"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func prefixes(t *testing.T, cidrs ...string) []netip.Prefix {
	t.Helper()
	var out []netip.Prefix
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func req(peer string, xff ...string) *http.Request {
	r, _ := http.NewRequest("GET", "http://console/", nil)
	r.RemoteAddr = peer
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientAddr(t *testing.T) {
	proxy := prefixes(t, "10.0.0.0/8", "fd00::/8")
	cases := []struct {
		name    string
		trusted []netip.Prefix
		r       *http.Request
		want    string
	}{
		{"no trusted proxies: the header is ignored", nil, req("10.1.1.1:5000", "203.0.113.7"), "10.1.1.1"},
		{"untrusted peer: the header is ignored entirely (a client cannot choose its address)", proxy, req("198.51.100.9:5000", "203.0.113.7"), "198.51.100.9"},
		{"untrusted peer with a header that names a trusted address", proxy, req("198.51.100.9:5000", "10.2.2.2"), "198.51.100.9"},
		{"trusted peer, one client", proxy, req("10.1.1.1:5000", "203.0.113.7"), "203.0.113.7"},
		{"the leftmost entry is never used: a client can prepend any address", proxy, req("10.1.1.1:5000", "1.1.1.1, 203.0.113.7"), "203.0.113.7"},
		{"a chain of proxies: the rightmost address that is not trusted", proxy, req("10.1.1.1:5000", "6.6.6.6, 203.0.113.7, 10.9.9.9, 10.8.8.8"), "203.0.113.7"},
		{"the header in several lines is one list", proxy, req("10.1.1.1:5000", "6.6.6.6", "203.0.113.7, 10.9.9.9"), "203.0.113.7"},
		{"every entry trusted: the peer address", proxy, req("10.1.1.1:5000", "10.2.2.2, 10.3.3.3"), "10.1.1.1"},
		{"no header: the peer address", proxy, req("10.1.1.1:5000"), "10.1.1.1"},
		{"a malformed entry is skipped", proxy, req("10.1.1.1:5000", "203.0.113.7, not-an-address, 10.9.9.9"), "203.0.113.7"},
		{"only malformed entries: the peer address", proxy, req("10.1.1.1:5000", "unknown, , garbage"), "10.1.1.1"},
		{"an address with a port", proxy, req("10.1.1.1:5000", "203.0.113.7:4711"), "203.0.113.7"},
		{"IPv6 client", proxy, req("10.1.1.1:5000", "2001:db8::1"), "2001:db8::1"},
		{"IPv6 client in brackets with a port", proxy, req("10.1.1.1:5000", "[2001:db8::1]:443"), "2001:db8::1"},
		{"IPv6 proxy peer", proxy, req("[fd00::5]:5000", "2001:db8::1"), "2001:db8::1"},
		{"IPv4-mapped peer is matched as IPv4", proxy, req("[::ffff:10.1.1.1]:5000", "203.0.113.7"), "203.0.113.7"},
		{"IPv4-mapped client address is written as IPv4", proxy, req("10.1.1.1:5000", "::ffff:203.0.113.7"), "203.0.113.7"},
		{"IPv4-mapped entry for a trusted IPv4 proxy is trusted", proxy, req("10.1.1.1:5000", "203.0.113.7, ::ffff:10.9.9.9"), "203.0.113.7"},
		{"a zone is dropped", proxy, req("10.1.1.1:5000", "fe80::1%eth0"), "fe80::1"},
		{"an untrusted peer is written in its normal form", nil, req("[::ffff:198.51.100.9]:5000"), "198.51.100.9"},
		{"a peer that is not host:port is kept as it is", nil, req("pipe"), "pipe"},
	}
	for _, c := range cases {
		if got := clientAddr(c.r, c.trusted); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Only the last entries are read, so a header with thousands of entries costs no more than a short one.
func TestClientAddrReadsAtMostTheLastEntries(t *testing.T) {
	proxy := prefixes(t, "10.0.0.0/8")
	h := "203.0.113.7"
	for i := 0; i < maxForwardedEntries+5; i++ {
		h += ", 10.0.0.1"
	}
	if got := clientAddr(req("10.1.1.1:5000", h), proxy); got != "10.1.1.1" {
		t.Fatalf("got %q: an address beyond the last %d entries must not be reached", got, maxForwardedEntries)
	}
}

// A client behind a trusted proxy that sends a different address in every request cannot grow the throttle without bound.
func TestMintedAddressesBehindATrustedProxyAreBounded(t *testing.T) {
	proxy := prefixes(t, "10.0.0.0/8")
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	th := newThrottle(3, 1_000_000, time.Minute, func() time.Time { return now })
	for i := 0; i < 30_000; i++ {
		th.fail(clientAddr(req("10.1.1.1:5000", fmt.Sprintf("2001:db8:%x::%x", i>>8, i&255)), proxy))
	}
	if n := th.size(); n > maxThrottleEntries+1 {
		t.Fatalf("%d entries", n)
	}
}

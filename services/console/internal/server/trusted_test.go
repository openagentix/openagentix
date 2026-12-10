package server_test

import (
	"net/http"
	"net/netip"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/server"
)

func loopbackProxy(o *server.Options) {
	o.AuthFailLimit, o.AuthFailLimitGlobal = 3, 1000
	o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
}

// Behind a trusted proxy one client that sends wrong tokens is locked out, and another client behind the same proxy still signs in.
func TestLockOutOfOneClientDoesNotLockAnotherBehindTheSameProxy(t *testing.T) {
	r := newRig(t, withOpts(loopbackProxy))
	bad := func(client string) int {
		resp, _ := r.do(t, "GET", "/api/v1/session", nil, "Authorization", "Bearer wrong", "X-Forwarded-For", client)
		return resp.StatusCode
	}
	good := func(client string) int {
		resp, _ := r.do(t, "GET", "/api/v1/session", nil, "X-Forwarded-For", client)
		return resp.StatusCode
	}
	for i := 0; i < 3; i++ {
		if c := bad("203.0.113.1"); c != 401 {
			t.Fatalf("failure %d: %d", i+1, c)
		}
	}
	if c := bad("203.0.113.1"); c != http.StatusTooManyRequests {
		t.Fatalf("the first client after 3 failures: %d", c)
	}
	if c := good("203.0.113.1"); c != http.StatusTooManyRequests {
		t.Fatalf("the first client with the right token during its back-off: %d", c)
	}
	if c := good("203.0.113.2"); c != 200 {
		t.Fatalf("the second client behind the same proxy: %d, it must not share the lock-out", c)
	}
}

// With no trusted proxy the header changes nothing: the peer is the client, so changing the header does not escape a lock-out.
func TestForwardedHeaderIsIgnoredWithoutTrustedProxies(t *testing.T) {
	r := newRig(t, withOpts(func(o *server.Options) { o.AuthFailLimit, o.AuthFailLimitGlobal = 3, 1000 }))
	for i := 0; i < 3; i++ {
		r.do(t, "GET", "/api/v1/session", nil, "Authorization", "Bearer wrong", "X-Forwarded-For", "203.0.113.1")
	}
	resp, _ := r.do(t, "GET", "/api/v1/session", nil, "X-Forwarded-For", "203.0.113.99")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("another header value escaped the lock-out: %d", resp.StatusCode)
	}
}

// A peer that is not trusted cannot choose its address either, even when trusted proxies are set.
func TestForwardedHeaderFromAnUntrustedPeerIsIgnored(t *testing.T) {
	r := newRig(t, withOpts(func(o *server.Options) {
		o.AuthFailLimit, o.AuthFailLimitGlobal = 3, 1000
		o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} // the test peer is 127.0.0.1: not trusted
	}))
	for i := 0; i < 3; i++ {
		r.do(t, "GET", "/api/v1/session", nil, "Authorization", "Bearer wrong", "X-Forwarded-For", "203.0.113.1")
	}
	resp, _ := r.do(t, "GET", "/api/v1/session", nil, "X-Forwarded-For", "203.0.113.99")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("an untrusted peer chose its address: %d", resp.StatusCode)
	}
}

// The header is never written to the log.
func TestForwardedHeaderIsNotLogged(t *testing.T) {
	r := newRig(t, withOpts(loopbackProxy))
	for i := 0; i < 5; i++ {
		r.do(t, "GET", "/api/v1/session", nil, "Authorization", "Bearer wrong", "X-Forwarded-For", "203.0.113.77-CANARY")
	}
	if got := r.logs.String() + r.audit.String(); containsAny(got, "203.0.113.77", "CANARY") {
		t.Fatalf("the forwarded header reached the log: %s", got)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}

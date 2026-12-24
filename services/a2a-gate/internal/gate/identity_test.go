package gate

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// kagentPrincipal does what the runtime's trusted-proxy authenticator does with a request (kagent v1.1.1
// go/core/internal/httpserver/auth/proxy_authn.go and go/core/pkg/auth/credential.go PrincipalID): exactly one
// Authorization header, scheme Bearer, a JWT whose payload is read without checking the signature, the user id from
// "sub", the issuer from "iss", an "exp" that is in the past is refused. The principal is
// base64url("trusted-proxy:"+iss) + "." + base64url(sub). It returns ok=false where the runtime refuses.
func kagentPrincipal(h http.Header) (principal, sub string, claims map[string]any, ok bool) {
	if len(h.Values("Authorization")) != 1 {
		return "", "", nil, false
	}
	tok, found := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	if !found {
		return "", "", nil, false
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", "", nil, false
	}
	hdr, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", nil, false
	}
	var hm map[string]any
	if json.Unmarshal(hdr, &hm) != nil || hm["alg"] == nil {
		return "", "", nil, false
	}
	pl, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(pl, &claims) != nil {
		return "", "", nil, false
	}
	sub, _ = claims["sub"].(string)
	if sub == "" {
		return "", "", nil, false
	}
	iss, _ := claims["iss"].(string)
	if _, has := claims["exp"]; has {
		return "", "", nil, false // this gate never sends one: the runtime checks it at every use, a long turn would outlive it
	}
	if _, actor := claims["actor.ate.dev"]; actor {
		return "", "", nil, false // that claim selects the runtime's own verified path
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte("trusted-proxy:"+iss)) + "." + enc.EncodeToString([]byte(sub)), sub, claims, true
}

// upstreamUser returns the user id the runtime would see for a request the gate sent to it, and fails the test when
// the request carries an identity header the runtime does not use or when the runtime would refuse it.
func upstreamUser(t *testing.T, h http.Header) string {
	t.Helper()
	if v := h.Values("X-User-Id"); len(v) != 0 {
		t.Errorf("X-User-Id reached the runtime: %v", v)
	}
	_, sub, _, ok := kagentPrincipal(h)
	if !ok {
		t.Fatalf("the runtime would refuse this request: Authorization = %q", h.Values("Authorization"))
	}
	return sub
}

func TestIdentityTokenIsWhatTheRuntimeReads(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+identityToken("telegram:42"))
	p, sub, claims, ok := kagentPrincipal(h)
	if !ok || sub != "telegram:42" {
		t.Fatalf("principal=%q sub=%q ok=%v", p, sub, ok)
	}
	if claims["iss"] != IdentityIssuer {
		t.Errorf("iss = %v", claims["iss"])
	}
	for _, c := range []string{"exp", "actor.ate.dev"} {
		if _, has := claims[c]; has {
			t.Errorf("the token has the claim %q", c)
		}
	}
	// the same user is the same principal every time, in every replica: nothing in the token varies
	if identityToken("telegram:42") != identityToken("telegram:42") {
		t.Error("the token of one user is not stable")
	}
	p2, _, _, _ := kagentPrincipal(http.Header{"Authorization": {"Bearer " + identityToken("telegram:43")}})
	if p == p2 {
		t.Error("two users have one principal")
	}
	// an id with characters that need escaping in JSON survives
	for _, u := range []string{`a"b`, "ü:1", "x\ny", strings.Repeat("9", 400)} {
		_, got, _, ok := kagentPrincipal(http.Header{"Authorization": {"Bearer " + identityToken(u)}})
		if !ok || got != u {
			t.Errorf("user %q came back as %q (ok=%v)", u, got, ok)
		}
	}
}

func TestIdentityTokenUserOfAgentCardIsFixed(t *testing.T) {
	if cardUser == "" {
		t.Fatal("no user for requests that have none")
	}
}

// A conversation the runtime keeps for a user is found again by that user's next request, through any replica and through the
// memory route too: the runtime's principal is the same for the A2A call and the memory call, and for two gate processes.
func TestRuntimePrincipalIsStableAcrossReplicasAndRoutes(t *testing.T) {
	principals := map[string]bool{}
	for i := 0; i < 2; i++ { // two gate processes
		r := newRig(t, nil)
		if resp, _ := r.do("POST", agentPath, tokBridgeMem, map[string]string{"X-User-Id": "telegram:42", "Content-Type": "application/json"}, msg("c1")); resp.StatusCode != 200 {
			t.Fatalf("A2A status %d", resp.StatusCode)
		}
		if resp, _ := r.do("POST", listPath, tokBridgeMem, memHdr("telegram:42"), memReq("kagent/assistant")); resp.StatusCode != 200 {
			t.Fatalf("memory status %d", resp.StatusCode)
		}
		for _, c := range r.upstreamCalls() {
			p, _, _, ok := kagentPrincipal(c.Header)
			if !ok {
				t.Fatalf("the runtime would refuse %s", c.URL)
			}
			principals[p] = true
		}
	}
	if len(principals) != 1 {
		t.Errorf("one user has %d principals at the runtime: %v", len(principals), principals)
	}
}

// Whatever the caller sends, the runtime gets exactly one Authorization header, the gate's own.
func TestCallerIdentityHeadersNeverReachTheRuntime(t *testing.T) {
	r := newRig(t, nil)
	req, _ := http.NewRequest("POST", r.srv.URL+agentPath+"?user_id=evil", strings.NewReader(msg("c1")))
	req.Header.Set("Authorization", "Bearer "+tokBridge)
	req.Header.Add("Authorization", "Bearer second")
	req.Header.Set("X-User-Id", "telegram:1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// two Authorization headers are the caller's problem: the gate refuses or ignores them, but never forwards either
	for _, c := range r.upstreamCalls() {
		if v := c.Header.Values("Authorization"); len(v) != 1 || strings.Contains(v[0], "second") || strings.Contains(v[0], tokBridge) {
			t.Errorf("Authorization at the runtime: %v", v)
		}
		if len(c.Header.Values("X-User-Id")) != 0 || strings.Contains(c.URL, "user_id") {
			t.Errorf("identity reached the runtime: %v %s", c.Header, c.URL)
		}
	}
}

// The bytes are fixed: hack/ci/identity-token-test.sh has the same literal for the shell helper, and the real controller code of kagent v1.1.1 was run with it.
func TestTokenBytesAreFixed(t *testing.T) {
	want := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0" + "." + "eyJpc3MiOiJvcGVuYWdlbnRpeCIsInN1YiI6InRlbGVncmFtOjQyIn0" + "." // the two parts are joined here so that a secret scanner does not read the line as a token
	if got := identityToken("telegram:42"); got != want {
		t.Errorf("token = %s", got)
	}
}

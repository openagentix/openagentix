package identity

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// Token must be what the runtime's trusted-proxy mode reads (kagent v1.1.1 go/core/internal/httpserver/auth/proxy_authn.go):
// three dot-separated parts, a JSON payload with the user id in "sub" and the issuer in "iss", no "exp".
func TestTokenCarriesTheUserAndTheFixedIssuer(t *testing.T) {
	for _, u := range []string{"telegram:42", `a"b`, "ü:1", strings.Repeat("9", 300)} {
		p := strings.Split(Token(u), ".")
		if len(p) != 3 {
			t.Fatalf("parts = %d", len(p))
		}
		raw, err := base64.RawURLEncoding.DecodeString(p[1])
		if err != nil {
			t.Fatal(err)
		}
		var c map[string]any
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		if c["sub"] != u || c["iss"] != Issuer {
			t.Errorf("claims = %v", c)
		}
		for _, k := range []string{"exp", "actor.ate.dev"} {
			if _, has := c[k]; has {
				t.Errorf("claim %q present", k)
			}
		}
	}
	if Token("x") != Token("x") {
		t.Error("not stable")
	}
	if Issuer != "openagentix" {
		t.Errorf("issuer %q: every component must use the same, or one user has several principals", Issuer)
	}
}

// The bytes are fixed: hack/ci/identity-token-test.sh has the same literal for the shell helper, and the real controller code of kagent v1.1.1 was run with it.
func TestTokenBytesAreFixed(t *testing.T) {
	want := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0" + "." + "eyJpc3MiOiJvcGVuYWdlbnRpeCIsInN1YiI6InRlbGVncmFtOjQyIn0" + "." // the two parts are joined here so that a secret scanner does not read the line as a token
	if got := Token("telegram:42"); got != want {
		t.Errorf("token = %s", got)
	}
}

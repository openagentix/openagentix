// Package identity builds the token that tells the runtime's controller who the user is (ADR 0006 Amendment 6).
// The controller (kagent in trusted-proxy mode) reads the user id from the "sub" claim of one Authorization bearer token and does
// not read X-User-Id. It does not check a signature, so the token is unsigned: it carries an identity, it is not a credential.
// No "exp": the controller checks it at every use and a turn can outlast a short lifetime. Same issuer and same token for the same
// user in every component, so the runtime has one principal per user whichever of our components sends the request.
package identity

import (
	"encoding/base64"
	"encoding/json"
)

// Issuer is the "iss" of every identity token (the A2A gate, the Telegram bridge, this tool and the CI helpers use the same one).
const Issuer = "openagentix"

// Default is the user id for a request that has none.
const Default = "schedule:default"

// Token returns the unsigned JWT for the user id.
func Token(user string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
	}{Issuer, user})
	return enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + enc.EncodeToString(claims) + "."
}

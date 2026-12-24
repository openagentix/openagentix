// identity.go builds the token that tells the runtime's controller who the user is (ADR 0006 Amendment 6).
// The controller (kagent in trusted-proxy mode) reads the user id from the "sub" claim of one Authorization bearer token and does
// not read X-User-Id. It does not check a signature, so the token is unsigned: it carries an identity, it is not a credential.
// No "exp": the controller checks it at every use and a turn can outlast a short lifetime. Same issuer and same token for the same
// user in every component, so the runtime has one principal per user whichever of our components sends the request.
package harness

import (
	"encoding/base64"
	"encoding/json"
)

// identityIssuer is the "iss" of every identity token (the A2A gate, the Telegram bridge, a2a-call and the CI helpers use the same one).
const identityIssuer = "openagentix"

// identityToken returns the unsigned JWT for the user id.
func identityToken(user string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
	}{identityIssuer, user})
	return enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + enc.EncodeToString(claims) + "."
}

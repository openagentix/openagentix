package gate

import (
	"encoding/base64"
	"encoding/json"
)

// How the runtime is told who the user is (ADR 0006 Amendment 6).
//
// The runtime's controller accepts a caller on its A2A and memory ports only with one "Authorization: Bearer <token>" header. It
// reads the user id from the token's "sub" claim and the authority from "iss", and it does not read X-User-Id or ?user_id=. The
// token is an identity carrier: the controller does not check a signature, so the network policy (only the gate, the egress
// proxy and the named callers reach the port) is what keeps any other pod from naming a user. The token has no "exp" claim,
// because the controller checks it at every use and one turn can outlast any short lifetime, and it has no "actor.ate.dev"
// claim, which would send it to the runtime's own verified path. Every part is fixed by the user id, so one user is one
// principal in every replica and across restarts.
const (
	// IdentityIssuer is the "iss" of every identity token we send. One value for every caller and every replica: the runtime's
	// principal id is made from it and the user id, so the same user has the same principal whichever of our components calls.
	IdentityIssuer = "openagentix"

	// cardUser is the user id for a request that has none (the agent card of a caller whose rule fixes no user).
	cardUser = "a2a-gate"
)

// identityToken is the unsigned JWT the runtime reads the user id from: {"alg":"none","typ":"JWT"}.{"iss":...,"sub":user}.
func identityToken(user string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
	}{IdentityIssuer, user})
	return enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + enc.EncodeToString(claims) + "."
}

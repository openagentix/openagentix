package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// The names that the status of a version and a tool adapter must agree on, and the checks that an adapter needs to read a version the way the logic does.

// CredentialSecretName is the name of the Secret that holds the credential of a remote server version, in the tools namespace (ADR 0033 section 4):
// toolserver.<namespace>.<server item name>.<first 16 hex of sha256 of the origin>. The origin is in normal form (Amendment 3, point 5), so a URL that differs
// only in its path, its case or a default port gives the same name, and another origin gives another name: a team cannot move a credential that the operator
// provisioned to a new host by publishing a version. Namespaces and item names cannot hold dots, so the name parses one way. ok is false when the URL has
// no normal form.
func CredentialSecretName(namespace, server, rawURL string) (string, bool) {
	o, ok := NormalOrigin(rawURL)
	if !ok {
		return "", false
	}
	sum := sha256.Sum256([]byte(o))
	return "toolserver." + namespace + "." + server + "." + hex.EncodeToString(sum[:8]), true
}

// NormalOrigin puts the origin of a URL in normal form (see normalOrigin).
func NormalOrigin(raw string) (string, bool) { return normalOrigin(raw) }

// InsideCluster says whether the host of an origin in normal form is inside the cluster: it ends in .svc or .svc.cluster.local (ADR 0033 Amendment 6, point 3).
func InsideCluster(origin string) bool {
	_, rest, found := strings.Cut(origin, "://")
	return found && insideCluster(rest)
}

// CouldServe says whether the version would be served if no cap and no wait held it back: it has a counting approval now, is accepted, is not blocked, may keep
// running and every server version it pins holds. It is what a controller that renders tool gateways asks to know which versions to make ready before the
// profile serves them.
func (r *VersionResult) CouldServe() bool {
	return counts(r) && r.Accepted && !r.Blocked && !r.seedUnknown && r.KeepRunning.Allowed && pinsOK(r) && !r.BeyondCap
}

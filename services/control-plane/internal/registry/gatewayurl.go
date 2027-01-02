package registry

import (
	"fmt"
	"regexp"
)

// The rules for the URL of a remote server version that the tool gateway guard of the chart enforces on the entry it is written into
// (charts/openagentix/templates/control-plane-guard-registry-gateway.yaml, ADR 0033 Amendment 9). They are checked here, when the version is evaluated, so that
// a URL that the guard would refuse at the write is not accepted, and the status of the version says why. The limits file
// (gateway-limits.json, in the test data of the tools adapter) holds a value just inside and just outside each rule, and the guard test reads it too: the two copies cannot
// differ without a red test.

// MaxURLAfterScheme is the most characters a URL may have after "http://" or "https://".
const MaxURLAfterScheme = 1000

var (
	// gatewayURLRE is the guard's rule for every remote URL: http or https, then 1 to MaxURLAfterScheme characters with no space, quote or backslash.
	gatewayURLRE = regexp.MustCompile(fmt.Sprintf(`^https?://[^\s"'\\]{1,%d}$`, MaxURLAfterScheme))
	// privateHostRE is the guard's rule for a URL with a private endpoint: a host inside the cluster, in lower case, with no trailing dot, whose labels start and
	// end with a letter or a digit, and a port of at most 5 digits.
	privateHostRE = regexp.MustCompile(`^https?://([a-z0-9]([-a-z0-9]*[a-z0-9])?[.])+svc([.]cluster[.]local)?(:[0-9]{1,5})?([/?#].*)?$`)
)

// GatewayURLProblem says, as a sentence, why the tool gateway guard would refuse the URL of a remote server version, or "" when it would not. A host inside
// the cluster (it ends in .svc or .svc.cluster.local, in any case, with or without a trailing dot) must be written in its canonical form: the controller does not
// rewrite a URL, and the guard's rule for a private endpoint reads the text as written.
func GatewayURLProblem(raw string) string {
	if !gatewayURLRE.MatchString(raw) {
		return fmt.Sprintf("the URL must be http or https followed by 1 to %d characters with no space, quote or backslash (the tool gateway cannot use another)", MaxURLAfterScheme)
	}
	if o, ok := normalOrigin(raw); ok && InsideCluster(o) && !privateHostRE.MatchString(raw) {
		return "the URL of a server inside the cluster must have a host written in lower case with no trailing dot and no underscore, as <service>.<namespace>.svc or <service>.<namespace>.svc.cluster.local (the tool gateway cannot use another form)"
	}
	return ""
}

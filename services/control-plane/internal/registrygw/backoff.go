package registrygw

import "time"

// The wait of a version that the controller cannot finish (ADR 0033 Amendment 9). A pass that fails, a render that the cluster refuses and a name that is taken
// all repeat work, so the wait grows: the first wait is Config.Backoff, each following wait is twice the one before, up to Config.MaxBackoff. It starts again
// from Config.Backoff when the inputs of the render change (the profile version, the server versions it pins or anything the render holds), because the
// refusal may be gone then.

// waitAfter is the wait after the n-th failure in a row (n is 1 for the first).
func waitAfter(n int, first, max time.Duration) time.Duration {
	d := first
	for i := 1; i < n && d < max; i++ {
		d *= 2
	}
	return min(d, max)
}

// renderKey names the inputs of a render: what a refusal of it depends on. The fingerprint covers every rendered object, the hashes cover the versions that
// it was made from.
func renderKey(g Gateway, out Rendered) string {
	k := out.Fingerprint + "/" + g.Hash
	for _, s := range g.Servers {
		k += "/" + s.Hash
	}
	return k
}

// nextGate is the gate after one more failure of the render with the given key: the count goes on when the key is the same as the last failure's and starts
// again at 1 when it is not.
func nextGate(prev gate, had bool, key, msg string, now time.Time, first, max time.Duration) gate {
	n := 1
	if had && prev.key == key {
		n = prev.fails + 1
	}
	return gate{at: now, until: now.Add(waitAfter(n, first, max)), key: key, fails: n, msg: msg}
}

// holds is true while a refused render must not be checked again: its inputs are the same as at the last failure and its wait has not passed. When an input
// changed, it is false, and the render is checked at once.
func (g gate) holds(key string, now time.Time) bool { return g.key == key && now.Before(g.until) }

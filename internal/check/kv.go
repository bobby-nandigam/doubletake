package check

import "strings"

// parseKV parses a history record Detail of the form "k1=v1 k2=v2 ..." into a
// map. The checker's temporal invariants (I5) read structured facts the
// simulator wrote into the history this way. Values themselves contain no
// spaces in the details the simulator emits, which keeps this parse exact.
func parseKV(detail string) map[string]string {
	out := map[string]string{}
	for _, tok := range strings.Fields(detail) {
		if i := strings.IndexByte(tok, '='); i > 0 {
			out[tok[:i]] = tok[i+1:]
		}
	}
	return out
}

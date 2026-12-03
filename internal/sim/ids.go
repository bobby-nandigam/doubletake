package sim

import "math/rand/v2"

// Razorpay entity IDs are a short prefix followed by an opaque token. We mirror
// the observable shape — prefix + 14 base-62 characters — so merchant code that
// stores, logs or pattern-matches IDs behaves as it would in production. The
// tokens are drawn from a dedicated RNG sub-stream so they are deterministic for
// a seed yet independent of customer/fault randomness. See DECISIONS.md D-007.
const (
	prefixOrder   = "order_"
	prefixPayment = "pay_"
	prefixRefund  = "rfnd_"
	prefixDispute = "disp_"
	tokenLen      = 14
)

const idAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// newID returns prefix + a 14-char token drawn from r.
func newID(r *rand.Rand, prefix string) string {
	b := make([]byte, len(prefix)+tokenLen)
	copy(b, prefix)
	for i := len(prefix); i < len(b); i++ {
		b[i] = idAlphabet[r.IntN(len(idAlphabet))]
	}
	return string(b)
}

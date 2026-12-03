// Package fault injects the real-world conditions that break merchant payment
// integrations: dropped, duplicated, delayed and reordered webhooks; API 5xx,
// slow responses and the commit-then-timeout (the server applied the change but
// the client saw a timeout). Every fault decision is driven by the engine's
// deterministic "fault" RNG sub-stream and recorded into a Plan, so a failing
// run replays exactly and the shrinker (M5) can switch individual faults off
// without perturbing the rest.
package fault

import "time"

// Policy sets how often each fault fires. All probabilities are in [0,1]; the
// zero Policy injects nothing (a clean baseline, used by the false-positive
// control apps). Durations bound the randomized delay a fault may add.
type Policy struct {
	// Webhook-delivery faults.
	WebhookDrop      float64       // P(a webhook is dropped entirely)
	WebhookDuplicate float64       // P(a webhook is delivered twice)
	WebhookDelay     float64       // P(a webhook's delivery is delayed, causing reordering)
	WebhookDelayMax  time.Duration // upper bound on the added delay

	// Merchant -> sim API faults (injected server-side).
	APIError      float64       // P(a mutating API call returns 5xx without committing)
	APISlow       float64       // P(a mutating API call responds slowly)
	APISlowMax    time.Duration // upper bound on the added latency
	CommitTimeout float64       // P(the call commits but the client sees a timeout)
}

// Chaos returns a middling policy that exercises every fault family — a good
// default for discovery runs.
func Chaos() Policy {
	return Policy{
		WebhookDrop:      0.15,
		WebhookDuplicate: 0.15,
		WebhookDelay:     0.25,
		WebhookDelayMax:  2 * time.Minute,
		APIError:         0.10,
		APISlow:          0.10,
		APISlowMax:       500 * time.Millisecond,
		CommitTimeout:    0.10,
	}
}

// None is the zero policy: no faults. Used by the correct-app controls.
func None() Policy { return Policy{} }

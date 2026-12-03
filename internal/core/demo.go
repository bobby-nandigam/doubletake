package core

import "time"

// RunDemo builds an Engine for seed, runs a small chaotic scenario on it, and
// returns the completed Engine (its History carries the full timeline).
//
// This is M1 scaffolding, not the real simulator — its only job is to exercise
// the clock, scheduler, RNG sub-streams and history hard enough that the
// determinism tests (and the `doubletake selftest` command) are meaningful. It
// deliberately mixes: randomized event timing, events that schedule follow-up
// events, two independent random streams, and same-instant ties. It will be
// replaced by real customer programs and faults in M2–M3.
func RunDemo(seed uint64) *Engine {
	e := New(seed)

	// A handful of "customers", each tapping at a random delay. Some retry,
	// scheduling a follow-up event — exercising event-driven recursion.
	cust := e.Stream("customer")
	nCustomers := 5 + cust.IntN(6) // 5..10
	for i := 0; i < nCustomers; i++ {
		id := i
		delay := time.Duration(cust.IntN(1000)) * time.Millisecond
		e.ScheduleAfter(delay, "tap", func(e *Engine) {
			e.Recordf("tap", "cust=%d", id)
			r := e.Stream("customer")
			if r.IntN(2) == 0 { // ~half retry
				e.ScheduleAfter(time.Duration(r.IntN(500))*time.Millisecond, "retry", func(e *Engine) {
					e.Recordf("retry", "cust=%d", id)
				})
			}
		})
	}

	// Independent "network" stream delivering webhooks, including several that
	// land on the exact same instant to exercise the (time, seq) tiebreak.
	net := e.Stream("network")
	for i := 0; i < 8; i++ {
		id := i
		e.ScheduleAt(Time(500*time.Millisecond), "webhook", func(e *Engine) {
			e.Recordf("webhook", "n=%d jitter=%d", id, net.IntN(100))
		})
	}

	e.Run()
	return e
}

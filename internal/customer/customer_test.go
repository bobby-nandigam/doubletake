package customer

import (
	"testing"

	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// setup builds an engine, simulator wired to a CorrectMerchant, and a session.
func setup(seed uint64) (*core.Engine, *sim.Simulator, *CorrectMerchant, *Session) {
	eng := core.New(seed)
	var m *CorrectMerchant
	// The merchant is the simulator's webhook sink, so webhooks reach it.
	s := sim.New(eng, sim.DefaultConfig(), sinkFunc(func(ev sim.WebhookEvent) { m.Deliver(ev) }))
	m = NewCorrectMerchant(eng, s)
	return eng, s, m, NewSession(eng, s, m)
}

// sinkFunc adapts a function to sim.WebhookSink.
type sinkFunc func(sim.WebhookEvent)

func (f sinkFunc) Deliver(ev sim.WebhookEvent) { f(ev) }

// runProgram runs a single program to quiescence (advancing well past all
// windows) and returns the correct merchant's observation of the cart.
func runProgram(seed uint64, prog func(*Session, string, int64)) (*core.Engine, *CorrectMerchant) {
	eng, _, m, sess := setup(seed)
	prog(sess, "CART-1", 50000)
	eng.Run() // drains all scheduled customer + timer events
	return eng, m
}

// The correct merchant must fulfil exactly once and never over-refund, for every
// non-dispute behaviour. These are the false-positive controls.
func TestCorrectMerchantNoFalsePositive(t *testing.T) {
	cases := map[string]func(*Session, string, int64){
		"DoubleTap":         (*Session).DoubleTap,
		"CloseTab":          (*Session).CloseTab,
		"RetryAfterFailure": (*Session).RetryAfterFailure,
		"SecondDevice":      (*Session).SecondDevice,
	}
	for name, prog := range cases {
		t.Run(name, func(t *testing.T) {
			_, m := runProgram(5, prog)
			o, _ := m.Observe("CART-1")
			if o.FulfilledCount != 1 {
				t.Fatalf("%s: fulfilled %d times, want exactly 1", name, o.FulfilledCount)
			}
			if o.RefundTotal != 0 {
				t.Fatalf("%s: unexpected refund total %d", name, o.RefundTotal)
			}
		})
	}
}

// Every program must be fully deterministic end to end.
func TestProgramsDeterministic(t *testing.T) {
	progs := map[string]func(*Session, string, int64){
		"DoubleTap":          (*Session).DoubleTap,
		"CloseTab":           (*Session).CloseTab,
		"RetryAfterFailure":  (*Session).RetryAfterFailure,
		"SecondDevice":       (*Session).SecondDevice,
		"DisputeAfterRefund": (*Session).DisputeAfterRefund,
	}
	for name, prog := range progs {
		t.Run(name, func(t *testing.T) {
			eng1, _ := runProgram(11, prog)
			eng2, _ := runProgram(11, prog)
			if eng1.History().Hash() != eng2.History().Hash() {
				t.Fatalf("%s: non-deterministic history", name)
			}
		})
	}
}

// SecondDevice must leave the second authorization auto-refunded (not captured),
// so no extra money is counted.
func TestSecondDeviceAutoRefundsExtra(t *testing.T) {
	eng, s, _, sess := setup(3)
	sess.SecondDevice("CART-1", 50000)
	eng.Run()

	captured := 0
	for _, id := range s.PaymentIDs() {
		if s.CapturedAmount(id) > 0 {
			captured++
		}
	}
	if captured != 1 {
		t.Fatalf("second-device left %d captured payments, want 1", captured)
	}
}

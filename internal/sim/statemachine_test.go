package sim

import (
	"fmt"
	"testing"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// checkInternalInvariants asserts the properties the simulator must *always*
// maintain about its own state — the money/state consistency a real payment
// processor guarantees. If any fail, the simulator (not a merchant) has a bug,
// and every downstream DOUBLETAKE result would be built on sand.
func checkInternalInvariants(t *testing.T, s *Simulator) {
	t.Helper()
	validPayment := map[string]bool{
		PaymentCreated: true, PaymentAuthorized: true, PaymentCaptured: true,
		PaymentFailed: true, PaymentRefunded: true,
	}

	// Refund entities must sum to each payment's amount_refunded.
	refundSum := map[string]int64{}
	for _, r := range s.refunds {
		refundSum[r.PaymentID] += r.Amount
	}

	capturedByOrder := map[string]int{}
	for _, p := range s.payments {
		if !validPayment[p.Status] {
			t.Fatalf("payment %s has invalid status %q", p.ID, p.Status)
		}
		// Captured flag agrees with status.
		wantCaptured := p.Status == PaymentCaptured || p.Status == PaymentRefunded
		if p.Captured != wantCaptured {
			t.Fatalf("payment %s: Captured=%v but status=%q", p.ID, p.Captured, p.Status)
		}
		// Refund bounds.
		if p.AmountRefunded < 0 || p.AmountRefunded > p.Amount {
			t.Fatalf("payment %s: amount_refunded %d out of [0,%d]", p.ID, p.AmountRefunded, p.Amount)
		}
		if refundSum[p.ID] != p.AmountRefunded {
			t.Fatalf("payment %s: refund entities sum to %d, amount_refunded=%d", p.ID, refundSum[p.ID], p.AmountRefunded)
		}
		// A payment marked fully refunded must actually be fully refunded.
		if p.Status == PaymentRefunded && p.AmountRefunded != p.Amount {
			t.Fatalf("payment %s: status refunded but amount_refunded=%d != amount=%d", p.ID, p.AmountRefunded, p.Amount)
		}
		if wantCaptured {
			capturedByOrder[p.OrderID]++
		}
	}

	// At most one captured payment per order (no accidental double-capture in
	// the sim itself), and a paid order's bookkeeping must be consistent.
	for _, o := range s.orders {
		if capturedByOrder[o.ID] > 1 {
			t.Fatalf("order %s backed by %d captured payments", o.ID, capturedByOrder[o.ID])
		}
		if o.Status == OrderPaid {
			if capturedByOrder[o.ID] != 1 {
				t.Fatalf("order %s is paid but has %d captured payments", o.ID, capturedByOrder[o.ID])
			}
			if o.AmountPaid != o.Amount || o.AmountDue != 0 {
				t.Fatalf("order %s paid but amount_paid=%d amount_due=%d (amount=%d)", o.ID, o.AmountPaid, o.AmountDue, o.Amount)
			}
		}
	}
}

// TestStateMachineRandomOps drives long random sequences of operations and
// asserts the internal invariants hold after every step, across many seeds.
// Illegal transitions are expected to be *rejected* (return an error), never to
// corrupt state.
func TestStateMachineRandomOps(t *testing.T) {
	for seed := uint64(0); seed < 40; seed++ {
		eng := core.New(seed)
		cfg := DefaultConfig()
		s := New(eng, cfg, nil)
		r := eng.Stream("test-driver")

		var orderIDs, paymentIDs, disputeIDs []string

		for step := 0; step < 300; step++ {
			switch r.IntN(10) {
			case 0:
				if o, e := s.CreateOrder(int64((r.IntN(5)+1)*10000), "INR", fmt.Sprintf("rcpt#%d", step)); e == nil {
					orderIDs = append(orderIDs, o.ID)
				}
			case 1:
				if len(orderIDs) > 0 {
					oid := orderIDs[r.IntN(len(orderIDs))]
					if p, e := s.CreatePayment(oid, "cust@upi"); e == nil {
						paymentIDs = append(paymentIDs, p.ID)
					}
				}
			case 2:
				if len(paymentIDs) > 0 {
					s.Authorize(paymentIDs[r.IntN(len(paymentIDs))]) // may be rejected; fine
				}
			case 3:
				if len(paymentIDs) > 0 {
					pid := paymentIDs[r.IntN(len(paymentIDs))]
					if p, ok := s.Payment(pid); ok {
						s.Capture(pid, p.Amount, p.Currency)
					}
				}
			case 4:
				if len(paymentIDs) > 0 {
					s.Fail(paymentIDs[r.IntN(len(paymentIDs))], "X", "random fail")
				}
			case 5:
				if len(paymentIDs) > 0 {
					pid := paymentIDs[r.IntN(len(paymentIDs))]
					amt := int64((r.IntN(6)) * 10000) // sometimes 0 => full, sometimes over
					s.CreateRefund(pid, amt, "")
				}
			case 6:
				if len(paymentIDs) > 0 {
					if d, e := s.RaiseDispute(paymentIDs[r.IntN(len(paymentIDs))], 0); e == nil {
						disputeIDs = append(disputeIDs, d.ID)
					}
				}
			case 7:
				if len(disputeIDs) > 0 {
					s.ResolveDispute(disputeIDs[r.IntN(len(disputeIDs))], r.IntN(2) == 0)
				}
			default:
				// Advance virtual time to trip collect-expiry / capture-window timers.
				eng.Advance(eng.Now().Add(time.Duration(r.IntN(20)) * time.Minute))
			}
			checkInternalInvariants(t, s)
		}
	}
}

// TestIllegalTransitionsRejected pins the negative fixtures: each illegal
// transition must return an error and leave state untouched.
func TestIllegalTransitionsRejected(t *testing.T) {
	eng := core.New(1)
	s := New(eng, DefaultConfig(), nil)

	// Capture before authorize.
	o, _ := s.CreateOrder(50000, "INR", "r")
	p, _ := s.CreatePayment(o.ID, "a@upi")
	if _, e := s.Capture(p.ID, 50000, "INR"); e == nil {
		t.Fatal("captured a created (unauthorized) payment")
	}
	// Refund before capture.
	if _, e := s.CreateRefund(p.ID, 10000, ""); e == nil {
		t.Fatal("refunded an uncaptured payment")
	}
	// Authorize then double-capture.
	s.Authorize(p.ID)
	if _, e := s.Capture(p.ID, 50000, "INR"); e != nil {
		t.Fatalf("first capture failed: %v", e)
	}
	if _, e := s.Capture(p.ID, 50000, "INR"); e == nil {
		t.Fatal("double-capture allowed")
	}
	// Over-refund.
	if _, e := s.CreateRefund(p.ID, 60000, ""); e == nil {
		t.Fatal("over-refund allowed")
	}
	// Second payment on a paid order.
	if _, e := s.CreatePayment(o.ID, "a@upi"); e == nil {
		t.Fatal("created a payment on an already-paid order")
	}
	checkInternalInvariants(t, s)
}

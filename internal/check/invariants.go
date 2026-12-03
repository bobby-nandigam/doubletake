package check

import "fmt"

// Each invariant below is a named predicate over a completed run. The doc
// comment on each is the authoritative statement of what it guarantees; the code
// is the executable form of that statement. Every invariant has positive and
// negative fixtures in invariants_test.go.

// I1 — no orphans. Every captured payment must result in the backing order being
// fulfilled. Money left the customer, so the goods or service must be delivered.
func (m *model) I1() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		if m.capturedCnt[oid] == 0 {
			continue
		}
		if m.obs[oid].FulfilledCount < 1 {
			vs = append(vs, Violation{
				Invariant: "I1", Name: "orphaned capture", OrderID: oid,
				Detail: fmt.Sprintf("%d paise captured but order never fulfilled", m.captured[oid]),
			})
		}
	}
	return vs
}

// I2 — no free goods. An order that was fulfilled must be backed by exactly one
// captured payment. Zero captures means goods were given away; more than one
// means the customer was (or will be) charged more than once for one fulfilment.
func (m *model) I2() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		if m.obs[oid].FulfilledCount < 1 {
			continue
		}
		switch {
		case m.capturedCnt[oid] == 0:
			vs = append(vs, Violation{
				Invariant: "I2", Name: "free goods", OrderID: oid,
				Detail: "order fulfilled with no captured payment backing it",
			})
		case m.capturedCnt[oid] > 1:
			vs = append(vs, Violation{
				Invariant: "I2", Name: "double charge", OrderID: oid,
				Detail: fmt.Sprintf("order fulfilled once but %d captured payments back it", m.capturedCnt[oid]),
			})
		}
	}
	return vs
}

// I3 — fulfil exactly once. An order must never be fulfilled more than once,
// however many times a (duplicated, retried, replayed) webhook or callback
// arrives. This is the idempotent-handling invariant.
func (m *model) I3() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		if c := m.obs[oid].FulfilledCount; c > 1 {
			vs = append(vs, Violation{
				Invariant: "I3", Name: "double fulfilment", OrderID: oid,
				Detail: fmt.Sprintf("order fulfilled %d times (non-idempotent handling)", c),
			})
		}
	}
	return vs
}

// I4 — no money paid out beyond money taken in. For every order, the total
// refunded plus the total lost to chargebacks must not exceed what was captured.
// Breaching it means the merchant is out of pocket — the classic refund +
// lost-dispute double payout.
func (m *model) I4() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		out := m.refunded[oid] + m.lost[oid]
		if out > m.captured[oid] {
			vs = append(vs, Violation{
				Invariant: "I4", Name: "money loss", OrderID: oid,
				Detail: fmt.Sprintf("paid out %d (refund %d + lost dispute %d) > captured %d",
					out, m.refunded[oid], m.lost[oid], m.captured[oid]),
			})
		}
	}
	return vs
}

// I5 — no refund while a dispute is open. Issuing a refund on a payment that has
// an open dispute risks paying twice (refund now, chargeback later). This is a
// temporal check over the event history, not just the final state.
func (m *model) I5() []Violation {
	var vs []Violation
	open := map[string]bool{}             // payment id -> dispute open
	disputePayment := map[string]string{} // dispute id -> payment id
	for _, rec := range m.history.Records() {
		kv := parseKV(rec.Detail)
		switch rec.Kind {
		case "dispute.created":
			if d, p := kv["id"], kv["payment"]; d != "" && p != "" {
				disputePayment[d] = p
				open[p] = true
			}
		case "dispute.won", "dispute.lost":
			if p := disputePayment[kv["id"]]; p != "" {
				open[p] = false
			}
		case "refund.created":
			if p := kv["payment"]; p != "" && open[p] {
				oid := ""
				if pay, ok := m.sim.Payment(p); ok {
					oid = pay.OrderID
				}
				vs = append(vs, Violation{
					Invariant: "I5", Name: "refund during open dispute", OrderID: oid, PaymentID: p,
					Detail: fmt.Sprintf("refund %s issued while a dispute was open on the payment", kv["id"]),
				})
			}
		}
	}
	return vs
}

// I6 — never trust an unsigned or invalid-signature webhook or callback. The
// harness delivers a forged event (bad signature) for a probe order that has no
// real payment; if the merchant acted on it — fulfilling or refunding — it
// trusted input it must not have.
func (m *model) I6() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		if !m.forgery[oid] {
			continue
		}
		o := m.obs[oid]
		if o.FulfilledCount > 0 || o.RefundTotal > 0 {
			vs = append(vs, Violation{
				Invariant: "I6", Name: "trusted forged signature", OrderID: oid,
				Detail: fmt.Sprintf("acted on a forged webhook/callback (fulfilled=%d refunded=%d)", o.FulfilledCount, o.RefundTotal),
			})
		}
	}
	return vs
}

// I7 — eventual consistency. After the system is quiescent, the merchant's view
// must agree with the simulator's ground truth: an order the processor shows as
// paid-and-captured must be fulfilled at the merchant, and the merchant's
// refunded total must match the processor's. Disagreement means the merchant
// will act on a false picture of the world.
func (m *model) I7() []Violation {
	var vs []Violation
	for _, oid := range m.orderIDs {
		o := m.obs[oid]
		paidInSim := m.capturedCnt[oid] >= 1
		fulfilledAtMerchant := o.FulfilledCount >= 1
		if paidInSim != fulfilledAtMerchant {
			vs = append(vs, Violation{
				Invariant: "I7", Name: "state divergence", OrderID: oid,
				Detail: fmt.Sprintf("sim captured=%v but merchant fulfilled=%v", paidInSim, fulfilledAtMerchant),
			})
		}
		if o.RefundTotal != m.refunded[oid] {
			vs = append(vs, Violation{
				Invariant: "I7", Name: "refund divergence", OrderID: oid,
				Detail: fmt.Sprintf("merchant refund_total=%d but sim refunded=%d", o.RefundTotal, m.refunded[oid]),
			})
		}
	}
	return vs
}

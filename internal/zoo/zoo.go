// Package zoo is the bug zoo: a set of small reference merchant integrations,
// each with one classic payment-handling bug, plus correct controls. They are
// in-process Go merchants driven by the customer programs and fault injector, so
// the whole detection story runs deterministically with no external runtimes.
// (The real-HTTP harness in internal/httpzoo runs the same behaviours as
// separate processes in other languages, to prove the bugs are not Go-specific.)
//
// Each merchant is the same behaviour-configured type; a Spec flips the switches
// that turn a correct integration into a buggy one. That keeps every bug a
// one-line difference from correct, which is exactly how these bugs appear in
// real codebases.
package zoo

import (
	"encoding/json"

	"github.com/bobby-nandigam/doubletake/internal/adapter"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// Spec is a merchant's behaviour. The zero-ish correct values are set by the
// catalog; a single changed field is a bug.
type Spec struct {
	Name string
	Bug  string // human description, or "" for a correct control
	// Expect names the invariant this app is designed to violate ("" = none).
	Expect string

	VerifyCallback   bool // verify the checkout callback signature (I6)
	VerifyWebhook    bool // verify each webhook signature (I6)
	FulfilOnCallback bool // fulfil when the browser callback arrives
	FulfilOnWebhook  bool // fulfil when the capture webhook arrives
	Idempotent       bool // fulfil at most once per order (I3)
	RefundOnDispute  bool // (buggy) issue a refund when a dispute opens (I5)
}

type cartState struct {
	orderID     string
	status      string
	fulfilled   int
	refundTotal int64
}

// Merchant is a behaviour-configured in-process integration implementing
// customer.Merchant, sim.WebhookSink and adapter.Adapter.
type Merchant struct {
	spec Spec
	eng  *core.Engine
	s    *sim.Simulator
	cfg  sim.Config

	carts   map[string]*cartState
	byOrder map[string]string
}

// NewMerchant builds a merchant from spec over simulator s.
func NewMerchant(eng *core.Engine, s *sim.Simulator, spec Spec) *Merchant {
	return &Merchant{
		spec: spec, eng: eng, s: s, cfg: s.Config(),
		carts: map[string]*cartState{}, byOrder: map[string]string{},
	}
}

// Name and Bug describe the app.
func (m *Merchant) Name() string { return m.spec.Name }
func (m *Merchant) Bug() string  { return m.spec.Bug }

// Checkout creates an order (idempotent per cart).
func (m *Merchant) Checkout(cart string, amount int64) (string, error) {
	if st, ok := m.carts[cart]; ok {
		return st.orderID, nil
	}
	o, e := m.s.CreateOrder(amount, m.cfg.Currency, cart)
	if e != nil {
		return "", e
	}
	m.carts[cart] = &cartState{orderID: o.ID, status: "created"}
	m.byOrder[o.ID] = cart
	return o.ID, nil
}

// PaymentCallback handles the browser callback.
func (m *Merchant) PaymentCallback(orderID, paymentID, signature string) error {
	if m.spec.VerifyCallback && !sim.VerifyPaymentSignature(m.cfg.KeySecret, orderID, paymentID, signature) {
		m.eng.Recordf("merchant.callback.rejected", "order=%s", orderID)
		return nil
	}
	if p, ok := m.s.Payment(paymentID); ok && p.Status == sim.PaymentAuthorized {
		m.s.Capture(paymentID, p.Amount, p.Currency)
	}
	if m.spec.FulfilOnCallback {
		m.fulfil(orderID, "callback")
	}
	return nil
}

// Deliver handles a webhook.
func (m *Merchant) Deliver(ev sim.WebhookEvent) {
	if m.spec.VerifyWebhook && !sim.VerifyBody(m.cfg.WebhookSecret, ev.Raw, ev.Signature) {
		m.eng.Recordf("merchant.webhook.rejected", "%s", ev.Name)
		return
	}
	var env struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity struct {
					ID      string `json:"id"`
					OrderID string `json:"order_id"`
				} `json:"entity"`
			} `json:"payment"`
			Refund struct {
				Entity struct {
					Amount    int64  `json:"amount"`
					PaymentID string `json:"payment_id"`
				} `json:"entity"`
			} `json:"refund"`
			Dispute struct {
				Entity struct {
					PaymentID string `json:"payment_id"`
				} `json:"entity"`
			} `json:"dispute"`
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Raw, &env) != nil {
		return
	}
	switch env.Event {
	case sim.EvtPaymentCaptured, sim.EvtOrderPaid:
		if m.spec.FulfilOnWebhook {
			m.fulfil(env.Payload.Payment.Entity.OrderID, "webhook")
		}
	case sim.EvtRefundProcessed:
		if p, ok := m.s.Payment(env.Payload.Refund.Entity.PaymentID); ok {
			if cart := m.byOrder[p.OrderID]; cart != "" {
				m.carts[cart].refundTotal += env.Payload.Refund.Entity.Amount
			}
		}
	case sim.EvtDisputeCreated:
		if m.spec.RefundOnDispute {
			// The bug: refund on receiving a dispute, while it is still open.
			m.s.CreateRefund(env.Payload.Dispute.Entity.PaymentID, 0, "")
		}
	}
}

func (m *Merchant) fulfil(orderID, via string) {
	cart := m.byOrder[orderID]
	if cart == "" {
		return
	}
	st := m.carts[cart]
	if m.spec.Idempotent && st.fulfilled > 0 {
		return
	}
	st.fulfilled++
	st.status = "fulfilled"
	m.eng.Recordf("merchant.fulfil", "cart=%s order=%s via=%s n=%d", cart, orderID, via, st.fulfilled)
}

// Observe returns the merchant's view of a cart.
func (m *Merchant) Observe(cart string) (adapter.Observation, error) {
	st, ok := m.carts[cart]
	if !ok {
		return adapter.Observation{OrderID: cart}, nil
	}
	return adapter.Observation{
		OrderID: st.orderID, Status: st.status,
		FulfilledCount: st.fulfilled, RefundTotal: st.refundTotal,
	}, nil
}

// Catalog is the full bug zoo: five buggy apps and two correct controls.
func Catalog() []Spec {
	correct := Spec{
		VerifyCallback: true, VerifyWebhook: true,
		FulfilOnCallback: true, FulfilOnWebhook: true, Idempotent: true,
	}
	return []Spec{
		// --- buggy apps, each one switch away from correct ---
		must(correct, func(s *Spec) {
			s.Name, s.Bug, s.Expect = "callback-trust", "fulfils on the browser callback without verifying its signature", "I6"
			s.VerifyCallback = false
		}),
		must(correct, func(s *Spec) {
			s.Name, s.Bug, s.Expect = "no-webhook-sig", "acts on webhooks without verifying X-Razorpay-Signature", "I6"
			s.VerifyWebhook = false
		}),
		must(correct, func(s *Spec) {
			s.Name, s.Bug, s.Expect = "non-idempotent", "fulfils on every event with no dedup, so duplicates double-fulfil", "I3"
			s.Idempotent = false
		}),
		must(correct, func(s *Spec) {
			s.Name, s.Bug, s.Expect = "callback-only", "fulfils only on the callback and ignores the webhook, orphaning closed-tab orders", "I1"
			s.FulfilOnWebhook = false
		}),
		must(correct, func(s *Spec) {
			s.Name, s.Bug, s.Expect = "refund-on-dispute", "refunds as soon as a dispute opens, risking a double payout if the dispute is also lost", "I5"
			s.RefundOnDispute = true
		}),
		// --- correct controls (must stay clean: false-positive guards) ---
		must(correct, func(s *Spec) { s.Name = "correct-both" }),
		must(correct, func(s *Spec) {
			s.Name = "correct-webhook-only"
			s.FulfilOnCallback = false // still correct: the webhook is the source of truth
		}),
	}
}

// must returns a copy of base with fn applied.
func must(base Spec, fn func(*Spec)) Spec {
	s := base
	fn(&s)
	return s
}

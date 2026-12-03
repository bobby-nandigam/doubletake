// Package customer models customer behaviour programs (double-tap, tab close,
// retry, second device, dispute-after-refund) and a reference correct merchant
// to exercise them against in-process. The programs are expressed as events
// scheduled on the core engine, so a seed replays them deterministically. In M4
// the same behaviours drive real bug-zoo merchant apps over HTTP; the in-process
// CorrectMerchant here serves as a false-positive control.
package customer

import (
	"encoding/json"

	"github.com/bobby-nandigam/doubletake/internal/adapter"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// Merchant is the merchant-facing surface a customer interacts with: starting
// checkout, and the browser returning with a payment result.
type Merchant interface {
	// Checkout creates an order for the cart and returns the order id.
	Checkout(cart string, amount int64) (orderID string, err error)
	// PaymentCallback is the customer's browser returning to the merchant with
	// the Razorpay result. A correct merchant verifies the signature before
	// trusting it.
	PaymentCallback(orderID, paymentID, signature string) error
}

// CorrectMerchant is a reference integration that does everything right:
//   - verifies the checkout callback signature (I6),
//   - verifies every webhook signature (I6),
//   - fulfils an order exactly once, idempotently, whether the trigger is the
//     callback or the webhook (I1, I3),
//   - never double-captures,
//   - tracks refunds from webhooks (for I4).
//
// It implements Merchant, sim.WebhookSink and adapter.Adapter, so it can be
// driven and observed exactly like a real zoo app.
type CorrectMerchant struct {
	eng *core.Engine
	s   *sim.Simulator
	cfg sim.Config

	carts   map[string]*cartState // cart id -> state
	byOrder map[string]string     // order id -> cart id
}

type cartState struct {
	orderID     string
	status      string
	fulfilled   int
	refundTotal int64
}

// NewCorrectMerchant builds a CorrectMerchant over simulator s.
func NewCorrectMerchant(eng *core.Engine, s *sim.Simulator) *CorrectMerchant {
	return &CorrectMerchant{
		eng:     eng,
		s:       s,
		cfg:     s.Config(),
		carts:   map[string]*cartState{},
		byOrder: map[string]string{},
	}
}

// Checkout creates an order and records the cart. It is idempotent per cart: a
// repeat checkout returns the existing order rather than creating a second one.
func (m *CorrectMerchant) Checkout(cart string, amount int64) (string, error) {
	if st, ok := m.carts[cart]; ok {
		return st.orderID, nil
	}
	o, e := m.s.CreateOrder(amount, m.cfg.Currency, cart)
	if e != nil {
		return "", e
	}
	m.carts[cart] = &cartState{orderID: o.ID, status: "created"}
	m.byOrder[o.ID] = cart
	m.eng.Recordf("merchant.checkout", "cart=%s order=%s", cart, o.ID)
	return o.ID, nil
}

// PaymentCallback handles the browser callback. The correct merchant verifies
// the signature, captures the payment (idempotently) and fulfils once.
func (m *CorrectMerchant) PaymentCallback(orderID, paymentID, signature string) error {
	if !sim.VerifyPaymentSignature(m.cfg.KeySecret, orderID, paymentID, signature) {
		m.eng.Recordf("merchant.callback.rejected", "order=%s bad signature", orderID)
		return nil // correct merchant: ignore an unverified callback
	}
	cart := m.byOrder[orderID]
	if cart == "" {
		return nil
	}
	// Capture if still capturable; "already captured" is fine (idempotent).
	if p, ok := m.s.Payment(paymentID); ok && p.Status == sim.PaymentAuthorized {
		m.s.Capture(paymentID, p.Amount, p.Currency)
	}
	m.fulfil(orderID, "callback")
	return nil
}

// Deliver handles a webhook. It verifies the signature, then fulfils (for
// capture/order.paid) or records a refund (for refund.processed), all
// idempotently.
func (m *CorrectMerchant) Deliver(ev sim.WebhookEvent) {
	if !sim.VerifyBody(m.cfg.WebhookSecret, ev.Raw, ev.Signature) {
		m.eng.Recordf("merchant.webhook.rejected", "%s bad signature", ev.Name)
		return // I6: never trust an unsigned/invalid webhook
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
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Raw, &env) != nil {
		return
	}
	switch env.Event {
	case sim.EvtPaymentCaptured, sim.EvtOrderPaid:
		if oid := env.Payload.Payment.Entity.OrderID; oid != "" {
			m.fulfil(oid, "webhook")
		}
	case sim.EvtRefundProcessed:
		if p, ok := m.s.Payment(env.Payload.Refund.Entity.PaymentID); ok {
			if cart := m.byOrder[p.OrderID]; cart != "" {
				m.carts[cart].refundTotal += env.Payload.Refund.Entity.Amount
			}
		}
	}
}

// fulfil marks an order fulfilled exactly once.
func (m *CorrectMerchant) fulfil(orderID, via string) {
	cart := m.byOrder[orderID]
	if cart == "" {
		return
	}
	st := m.carts[cart]
	if st.fulfilled > 0 {
		return // idempotent: already fulfilled
	}
	st.fulfilled = 1
	st.status = "fulfilled"
	m.eng.Recordf("merchant.fulfil", "cart=%s order=%s via=%s", cart, orderID, via)
}

// Observe returns the merchant's view of a cart, for the checker.
func (m *CorrectMerchant) Observe(cart string) (adapter.Observation, error) {
	st, ok := m.carts[cart]
	if !ok {
		return adapter.Observation{OrderID: cart}, nil
	}
	return adapter.Observation{
		OrderID:        st.orderID,
		Status:         st.status,
		FulfilledCount: st.fulfilled,
		RefundTotal:    st.refundTotal,
	}, nil
}

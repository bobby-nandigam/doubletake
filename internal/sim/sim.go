// Package sim is the deterministic, Razorpay-API-compatible payment backend at
// the centre of DOUBLETAKE. It models the UPI payment lifecycle — order ->
// payment created -> authorized -> captured | failed, plus refunds, the
// late-authorization auto-refund window, and the dispute lifecycle — as an
// explicit state machine driven entirely by the core engine's virtual clock.
//
// The simulator never starts goroutines, never reads the wall clock, and draws
// all randomness from engine sub-streams, so a scenario replayed with the same
// seed produces a byte-identical history. Faults (dropped/duplicated/reordered
// webhooks, commit-then-timeout) live in the fault injector (M3) at the HTTP and
// webhook-delivery boundaries, not in here: this state machine is always
// internally correct, and property tests hold it to that.
package sim

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// baseUnix anchors virtual time (which starts at 0) to a plausible wall-clock
// instant so that created_at fields look real. 2023-11-14T22:13:20Z.
const baseUnix int64 = 1_700_000_000

// Config parameterizes a Simulator.
type Config struct {
	KeyID         string        // API key id (HTTP Basic username), e.g. rzp_test_*
	WebhookSecret string        // signs webhook bodies (X-Razorpay-Signature)
	KeySecret     string        // signs checkout callbacks; HTTP Basic password
	AccountID     string        // appears in webhook envelopes
	AuthTimeout   time.Duration // a "created" UPI collect that is not acted on fails after this
	CaptureWindow time.Duration // an "authorized" payment not captured within this is auto-refunded
	Currency      string        // default currency, e.g. "INR"
}

// DefaultConfig returns a Config with test-friendly windows and secrets.
func DefaultConfig() Config {
	return Config{
		KeyID:         "rzp_test_doubletake",
		WebhookSecret: "whsec_doubletake_test",
		KeySecret:     "keysec_doubletake_test",
		AccountID:     "acc_DoubleTake0001",
		AuthTimeout:   5 * time.Minute,
		CaptureWindow: 15 * time.Minute,
		Currency:      "INR",
	}
}

// Simulator holds all payment state for one run.
type Simulator struct {
	eng  *core.Engine
	cfg  Config
	sink WebhookSink
	ids  *rand.Rand

	orders   map[string]*Order
	payments map[string]*Payment
	refunds  map[string]*Refund
	disputes map[string]*Dispute

	openDispute  map[string]string // paymentID -> disputeID while a dispute is open
	lostDisputes map[string]int64  // paymentID -> amount clawed back by lost disputes
}

// New creates a Simulator bound to engine eng, delivering webhooks to sink
// (nil means a fresh RecordingSink).
func New(eng *core.Engine, cfg Config, sink WebhookSink) *Simulator {
	if sink == nil {
		sink = &RecordingSink{}
	}
	if cfg.Currency == "" {
		cfg.Currency = "INR"
	}
	return &Simulator{
		eng:          eng,
		cfg:          cfg,
		sink:         sink,
		ids:          eng.Stream("ids"),
		orders:       map[string]*Order{},
		payments:     map[string]*Payment{},
		refunds:      map[string]*Refund{},
		disputes:     map[string]*Dispute{},
		openDispute:  map[string]string{},
		lostDisputes: map[string]int64{},
	}
}

// Config returns the simulator's configuration.
func (s *Simulator) Config() Config { return s.cfg }

func (s *Simulator) nowUnix() int64 {
	return baseUnix + int64(time.Duration(s.eng.Now())/time.Second)
}

func badRequest(format string, args ...any) *APIError {
	return &APIError{Code: errBadRequest, Description: fmt.Sprintf(format, args...)}
}

// ---- Orders -------------------------------------------------------------

// CreateOrder creates an order for amount paise. receipt is the merchant's own
// reference (optional).
func (s *Simulator) CreateOrder(amount int64, currency, receipt string) (*Order, *APIError) {
	if amount <= 0 {
		return nil, badRequest("amount must be a positive integer in paise")
	}
	if currency == "" {
		currency = s.cfg.Currency
	}
	o := &Order{
		ID:        newID(s.ids, prefixOrder),
		Entity:    "order",
		Amount:    amount,
		AmountDue: amount,
		Currency:  currency,
		Receipt:   receipt,
		Status:    OrderCreated,
		CreatedAt: s.nowUnix(),
	}
	s.orders[o.ID] = o
	s.eng.Recordf("order.created", "id=%s amount=%d", o.ID, amount)
	return o, nil
}

// ---- Payments -----------------------------------------------------------

// CreatePayment initiates a UPI payment attempt against an order (what the
// checkout does). The payment starts in "created". If it is not acted on within
// the AuthTimeout it auto-fails, modelling UPI collect-request expiry.
func (s *Simulator) CreatePayment(orderID, vpa string) (*Payment, *APIError) {
	o, ok := s.orders[orderID]
	if !ok {
		return nil, badRequest("order %s does not exist", orderID)
	}
	if o.Status == OrderPaid {
		return nil, badRequest("order %s is already paid", orderID)
	}
	p := &Payment{
		ID:        newID(s.ids, prefixPayment),
		Entity:    "payment",
		Amount:    o.Amount,
		Currency:  o.Currency,
		Status:    PaymentCreated,
		OrderID:   orderID,
		Method:    "upi",
		VPA:       vpa,
		CreatedAt: s.nowUnix(),
	}
	s.payments[p.ID] = p
	o.Attempts++
	if o.Status == OrderCreated {
		o.Status = OrderAttempted
	}
	s.eng.Recordf("payment.created", "id=%s order=%s", p.ID, orderID)

	// UPI collect expiry: if still "created" when the window elapses, fail it.
	pid := p.ID
	s.eng.ScheduleAfter(s.cfg.AuthTimeout, "upi.collect.expire", func(*core.Engine) {
		if cur, ok := s.payments[pid]; ok && cur.Status == PaymentCreated {
			s.Fail(pid, "BAD_REQUEST_PAYMENT_TIMED_OUT", "UPI collect request expired")
		}
	})
	return p, nil
}

// Authorize moves a created payment to authorized (customer approved on their
// UPI app). Calling it on a payment the merchant had given up on models a late
// authorization; the CaptureWindow auto-refund then applies.
func (s *Simulator) Authorize(paymentID string) (*Payment, *APIError) {
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, badRequest("payment %s does not exist", paymentID)
	}
	if p.Status != PaymentCreated {
		return nil, badRequest("payment %s cannot be authorized from status %q", paymentID, p.Status)
	}
	p.Status = PaymentAuthorized
	s.eng.Recordf("payment.authorized", "id=%s", paymentID)
	s.emit(EvtPaymentAuthd, []string{"payment"}, payloadPayment(p))

	// Auto-refund window: an authorized-but-uncaptured payment is reversed if
	// the merchant never captures it in time.
	pid := p.ID
	s.eng.ScheduleAfter(s.cfg.CaptureWindow, "auth.capture.window", func(*core.Engine) {
		if cur, ok := s.payments[pid]; ok && cur.Status == PaymentAuthorized {
			s.autoRefundUncaptured(pid)
		}
	})
	return p, nil
}

// Capture moves an authorized payment to captured (money moves to the merchant)
// and marks the backing order paid. amount and currency must match the payment
// exactly: v1 supports only full capture (see DECISIONS.md D-009). Capturing an
// already-captured payment is rejected, as Razorpay does — the money moves once.
func (s *Simulator) Capture(paymentID string, amount int64, currency string) (*Payment, *APIError) {
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, badRequest("payment %s does not exist", paymentID)
	}
	switch p.Status {
	case PaymentCaptured:
		return nil, badRequest("payment %s is already captured", paymentID)
	case PaymentAuthorized:
		// ok
	default:
		return nil, badRequest("payment %s cannot be captured from status %q", paymentID, p.Status)
	}
	if currency == "" {
		currency = p.Currency
	}
	if amount != p.Amount || currency != p.Currency {
		return nil, badRequest("capture amount/currency must equal the authorized payment (want %d %s)", p.Amount, p.Currency)
	}
	p.Status = PaymentCaptured
	p.Captured = true
	s.eng.Recordf("payment.captured", "id=%s amount=%d", paymentID, amount)

	// Mark the order paid.
	if o, ok := s.orders[p.OrderID]; ok {
		o.Status = OrderPaid
		o.AmountPaid = amount
		o.AmountDue = o.Amount - amount
	}
	s.emit(EvtPaymentCaptured, []string{"payment"}, payloadPayment(p))
	if o, ok := s.orders[p.OrderID]; ok {
		s.emit(EvtOrderPaid, []string{"payment", "order"}, mergePayload(payloadPayment(p), payloadOrder(o)))
	}
	return p, nil
}

// Fail moves a created payment to failed.
func (s *Simulator) Fail(paymentID, code, reason string) (*Payment, *APIError) {
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, badRequest("payment %s does not exist", paymentID)
	}
	if p.Status != PaymentCreated {
		return nil, badRequest("payment %s cannot fail from status %q", paymentID, p.Status)
	}
	p.Status = PaymentFailed
	p.ErrorCode = code
	p.ErrorReason = reason
	s.eng.Recordf("payment.failed", "id=%s code=%s", paymentID, code)
	s.emit(EvtPaymentFailed, []string{"payment"}, payloadPayment(p))
	return p, nil
}

// ---- Refunds ------------------------------------------------------------

// CreateRefund refunds amount paise of a captured payment. amount<=0 means a
// full refund of the remaining captured balance.
func (s *Simulator) CreateRefund(paymentID string, amount int64, speed string) (*Refund, *APIError) {
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, badRequest("payment %s does not exist", paymentID)
	}
	if p.Status != PaymentCaptured && p.Status != PaymentRefunded {
		return nil, badRequest("payment %s is not captured (status %q)", paymentID, p.Status)
	}
	remaining := p.Amount - p.AmountRefunded
	if amount <= 0 {
		amount = remaining
	}
	if amount > remaining {
		return nil, badRequest("refund %d exceeds refundable balance %d on payment %s", amount, remaining, paymentID)
	}
	if speed == "" {
		speed = RefundNormal
	}
	r := &Refund{
		ID:        newID(s.ids, prefixRefund),
		Entity:    "refund",
		Amount:    amount,
		Currency:  p.Currency,
		PaymentID: paymentID,
		Status:    RefundProcessed,
		Speed:     speed,
		CreatedAt: s.nowUnix(),
	}
	s.refunds[r.ID] = r
	p.AmountRefunded += amount
	full := RefundProcessed
	p.RefundStatus = &full
	if p.AmountRefunded == p.Amount {
		p.Status = PaymentRefunded
	}
	s.eng.Recordf("refund.created", "id=%s payment=%s amount=%d", r.ID, paymentID, amount)
	s.emit(EvtRefundCreated, []string{"refund"}, payloadRefund(r))
	s.emit(EvtRefundProcessed, []string{"refund"}, payloadRefund(r))
	return r, nil
}

// autoRefundUncaptured reverses an authorized-but-never-captured payment when
// its capture window lapses. No money ever reached the merchant, so this is a
// status reversal (modelled as a failed payment with a reversal reason), not a
// Refund entity.
func (s *Simulator) autoRefundUncaptured(paymentID string) {
	p := s.payments[paymentID]
	p.Status = PaymentFailed
	p.ErrorCode = "BAD_REQUEST_PAYMENT_AUTO_REFUNDED"
	p.ErrorReason = "authorized payment not captured within window; auto-refunded"
	s.eng.Recordf("payment.auto_refunded", "id=%s", paymentID)
	s.emit(EvtPaymentFailed, []string{"payment"}, payloadPayment(p))
}

// ---- Disputes -----------------------------------------------------------

// RaiseDispute opens a dispute (chargeback) against a captured payment.
func (s *Simulator) RaiseDispute(paymentID string, amount int64) (*Dispute, *APIError) {
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, badRequest("payment %s does not exist", paymentID)
	}
	if p.Status != PaymentCaptured && p.Status != PaymentRefunded {
		return nil, badRequest("payment %s is not captured (status %q)", paymentID, p.Status)
	}
	if amount <= 0 {
		amount = p.Amount
	}
	d := &Dispute{
		ID:        newID(s.ids, prefixDispute),
		Entity:    "dispute",
		PaymentID: paymentID,
		Amount:    amount,
		Currency:  p.Currency,
		Status:    DisputeOpen,
		Phase:     "chargeback",
		CreatedAt: s.nowUnix(),
	}
	s.disputes[d.ID] = d
	s.openDispute[paymentID] = d.ID
	s.eng.Recordf("dispute.created", "id=%s payment=%s amount=%d", d.ID, paymentID, amount)
	s.emit(EvtDisputeCreated, []string{"payment", "dispute"}, mergePayload(payloadPayment(p), payloadDispute(d)))
	return d, nil
}

// ResolveDispute closes a dispute. If the merchant loses, the disputed amount is
// clawed back (a chargeback debit) and tracked against the payment.
func (s *Simulator) ResolveDispute(disputeID string, won bool) (*Dispute, *APIError) {
	d, ok := s.disputes[disputeID]
	if !ok {
		return nil, badRequest("dispute %s does not exist", disputeID)
	}
	if d.Status != DisputeOpen && d.Status != DisputeUnderReview {
		return nil, badRequest("dispute %s is already resolved (%q)", disputeID, d.Status)
	}
	delete(s.openDispute, d.PaymentID)
	if won {
		d.Status = DisputeWon
		s.eng.Recordf("dispute.won", "id=%s", disputeID)
		s.emit(EvtDisputeWon, []string{"dispute"}, payloadDispute(d))
	} else {
		d.Status = DisputeLost
		s.lostDisputes[d.PaymentID] += d.Amount
		s.eng.Recordf("dispute.lost", "id=%s amount=%d", disputeID, d.Amount)
		s.emit(EvtDisputeLost, []string{"dispute"}, payloadDispute(d))
	}
	return d, nil
}

// ---- Read accessors (ground truth for the checker and tests) ------------

// Order returns the order with the given id.
func (s *Simulator) Order(id string) (*Order, bool) { o, ok := s.orders[id]; return o, ok }

// Payment returns the payment with the given id.
func (s *Simulator) Payment(id string) (*Payment, bool) { p, ok := s.payments[id]; return p, ok }

// Refund returns the refund with the given id.
func (s *Simulator) Refund(id string) (*Refund, bool) { r, ok := s.refunds[id]; return r, ok }

// Dispute returns the dispute with the given id.
func (s *Simulator) Dispute(id string) (*Dispute, bool) { d, ok := s.disputes[id]; return d, ok }

// PaymentIDs returns the ids of every payment, sorted, so callers (the checker,
// tests) can enumerate deterministically.
func (s *Simulator) PaymentIDs() []string { return sortedKeys(s.payments) }

// OrderIDs returns the ids of every order, sorted.
func (s *Simulator) OrderIDs() []string { return sortedKeys(s.orders) }

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CapturedAmount is how much money actually reached the merchant for a payment.
func (s *Simulator) CapturedAmount(paymentID string) int64 {
	p, ok := s.payments[paymentID]
	if !ok {
		return 0
	}
	if p.Status == PaymentCaptured || p.Status == PaymentRefunded {
		return p.Amount
	}
	return 0
}

// LostDisputeAmount is the total clawed back by lost disputes on a payment.
func (s *Simulator) LostDisputeAmount(paymentID string) int64 { return s.lostDisputes[paymentID] }

// DisputeOpenOn reports whether an unresolved dispute exists for the payment.
func (s *Simulator) DisputeOpenOn(paymentID string) bool {
	_, ok := s.openDispute[paymentID]
	return ok
}

// ---- Webhook emission ---------------------------------------------------

// emit builds, signs, records and delivers a webhook event.
func (s *Simulator) emit(name string, contains []string, payload map[string]json.RawMessage) {
	env := eventEnvelope{
		Entity:    "event",
		AccountID: s.cfg.AccountID,
		Event:     name,
		Contains:  contains,
		Payload:   payload,
		CreatedAt: s.nowUnix(),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		panic("sim: webhook marshal failed: " + err.Error()) // only unmarshalable types; never at runtime
	}
	ev := WebhookEvent{Name: name, Raw: raw, Signature: SignBody(s.cfg.WebhookSecret, raw)}
	s.eng.Recordf("webhook.emit", "%s", name)
	s.sink.Deliver(ev)
}

func wrapEntity(v any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"entity": v})
	return b
}

func payloadPayment(p *Payment) map[string]json.RawMessage {
	return map[string]json.RawMessage{"payment": wrapEntity(p)}
}
func payloadOrder(o *Order) map[string]json.RawMessage {
	return map[string]json.RawMessage{"order": wrapEntity(o)}
}
func payloadRefund(r *Refund) map[string]json.RawMessage {
	return map[string]json.RawMessage{"refund": wrapEntity(r)}
}
func payloadDispute(d *Dispute) map[string]json.RawMessage {
	return map[string]json.RawMessage{"dispute": wrapEntity(d)}
}

func mergePayload(parts ...map[string]json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, p := range parts {
		for k, v := range p {
			out[k] = v
		}
	}
	return out
}

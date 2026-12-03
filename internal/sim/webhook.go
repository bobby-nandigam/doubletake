package sim

import "encoding/json"

// Webhook event names Razorpay sends for the surface we cover.
const (
	EvtOrderPaid       = "order.paid"
	EvtPaymentAuthd    = "payment.authorized"
	EvtPaymentCaptured = "payment.captured"
	EvtPaymentFailed   = "payment.failed"
	EvtRefundCreated   = "refund.created"
	EvtRefundProcessed = "refund.processed"
	EvtDisputeCreated  = "payment.dispute.created"
	EvtDisputeWon      = "payment.dispute.won"
	EvtDisputeLost     = "payment.dispute.lost"
)

// WebhookEvent is a Razorpay-shaped webhook payload together with the signature
// the receiver should see. Raw is the exact JSON bytes that were signed; a
// correct merchant verifies Signature against Raw, so the two must travel
// together and never be re-marshalled apart.
type WebhookEvent struct {
	Name      string // the event name, e.g. "payment.captured"
	Raw       []byte // exact signed JSON body
	Signature string // hex(HMAC_SHA256(webhookSecret, Raw))
}

// eventEnvelope is the top-level webhook JSON structure.
type eventEnvelope struct {
	Entity    string                     `json:"entity"` // always "event"
	AccountID string                     `json:"account_id"`
	Event     string                     `json:"event"`
	Contains  []string                   `json:"contains"`
	Payload   map[string]json.RawMessage `json:"payload"`
	CreatedAt int64                      `json:"created_at"`
}

// WebhookSink receives delivered webhooks. The default in-process sink records
// them (RecordingSink); the HTTP server's sink POSTs them to the merchant URL.
// The fault injector (M3) wraps a sink to drop, duplicate, delay or reorder
// events without the simulator knowing — so faults are modelled at the delivery
// boundary, exactly where they occur in production.
type WebhookSink interface {
	Deliver(ev WebhookEvent)
}

// RecordingSink is a WebhookSink that keeps every delivered event in order. It
// is the default sink and the one tests assert against.
type RecordingSink struct {
	Events []WebhookEvent
}

// Deliver appends ev.
func (s *RecordingSink) Deliver(ev WebhookEvent) { s.Events = append(s.Events, ev) }

// Names returns the delivered event names in order, for convenient assertions.
func (s *RecordingSink) Names() []string {
	out := make([]string, len(s.Events))
	for i, e := range s.Events {
		out[i] = e.Name
	}
	return out
}

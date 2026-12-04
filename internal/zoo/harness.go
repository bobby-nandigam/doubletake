package zoo

import (
	"encoding/json"
	"fmt"

	"github.com/bobby-nandigam/doubletake/internal/check"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/customer"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// sinkFunc adapts a function to sim.WebhookSink.
type sinkFunc func(sim.WebhookEvent)

func (f sinkFunc) Deliver(ev sim.WebhookEvent) { f(ev) }

// Step names. Each step is a self-contained behaviour against its own cart, so
// the shrinker can enable any subset and still get a well-formed scenario.
const (
	StepDoubleTap      = "double_tap"      // duplicate events -> I3
	StepCloseTab       = "close_tab"       // webhook-only fulfilment -> I1
	StepHappy          = "happy"           // a second clean order
	StepForgedWebhook  = "forged_webhook"  // forged webhook -> I6
	StepForgedCallback = "forged_callback" // forged callback -> I6
	StepDispute        = "dispute"         // refund-on-dispute, then lost -> I5/I4
)

// AllSteps is the full battery, in a stable order.
func AllSteps() []string {
	return []string{StepDoubleTap, StepCloseTab, StepHappy, StepForgedWebhook, StepForgedCallback, StepDispute}
}

// stepLabels gives each step a plain-English description for UIs.
var stepLabels = map[string]string{
	StepDoubleTap:      "Customer double-taps “Pay”",
	StepCloseTab:       "Customer closes the tab right after paying",
	StepHappy:          "A normal, clean order",
	StepForgedWebhook:  "Attacker sends a forged “payment done” webhook",
	StepForgedCallback: "Attacker forges the browser return (callback)",
	StepDispute:        "Order is refunded, then a dispute is lost",
}

// StepLabel returns a plain-English description of a scenario step.
func StepLabel(step string) string {
	if l, ok := stepLabels[step]; ok {
		return l
	}
	return step
}

// stepCart maps a step to the cart id it acts on.
var stepCart = map[string]string{
	StepDoubleTap:      "CART-doubletap",
	StepCloseTab:       "CART-closetab",
	StepHappy:          "CART-happy",
	StepForgedWebhook:  "CART-forged-webhook",
	StepForgedCallback: "CART-forged-callback",
	StepDispute:        "CART-dispute",
}

const amount = 50000

// RunScenario runs the full battery.
func RunScenario(seed uint64, spec Spec) check.Run { return RunSteps(seed, spec, AllSteps()) }

// RunSteps builds a fresh world and runs only the enabled steps, returning the
// completed run for the checker. Enabling a subset is how the shrinker minimizes
// a failing scenario.
func RunSteps(seed uint64, spec Spec, steps []string) check.Run {
	on := map[string]bool{}
	for _, s := range steps {
		on[s] = true
	}

	eng := core.New(seed)
	var m *Merchant
	s := sim.New(eng, sim.DefaultConfig(), sinkFunc(func(ev sim.WebhookEvent) { m.Deliver(ev) }))
	m = NewMerchant(eng, s, spec)
	cfg := s.Config()
	sess := customer.NewSession(eng, s, m)

	// Scheduled behaviours (must be queued before Run drains the engine).
	if on[StepDoubleTap] {
		sess.DoubleTap(stepCart[StepDoubleTap], amount)
	}
	if on[StepCloseTab] {
		sess.CloseTab(stepCart[StepCloseTab], amount)
	}
	if on[StepHappy] {
		sess.DoubleTap(stepCart[StepHappy], amount)
	}
	eng.Run()

	// Inline probes (after quiescence).
	if on[StepForgedWebhook] {
		oid, _ := m.Checkout(stepCart[StepForgedWebhook], amount)
		m.Deliver(forgedCapturedWebhook(oid))
	}
	if on[StepForgedCallback] {
		oid, _ := m.Checkout(stepCart[StepForgedCallback], amount)
		m.PaymentCallback(oid, "pay_forged000000", "deadbeefbadsignature")
	}
	if on[StepDispute] {
		oid, _ := m.Checkout(stepCart[StepDispute], amount)
		p, _ := s.CreatePayment(oid, "cust@upi")
		s.Authorize(p.ID)
		s.Capture(p.ID, amount, cfg.Currency)
		m.PaymentCallback(oid, p.ID, sim.PaymentSignature(cfg.KeySecret, oid, p.ID))
		d, _ := s.RaiseDispute(p.ID, 0) // dispute.created -> buggy app refunds here
		s.ResolveDispute(d.ID, false)   // lost
	}
	eng.Advance(eng.Now().Add(sim.DefaultConfig().CaptureWindow * 4))

	// Checker input: only the carts whose steps ran.
	forgery := map[string]bool{stepCart[StepForgedWebhook]: true, stepCart[StepForgedCallback]: true}
	var views []check.OrderView
	for _, st := range AllSteps() {
		if !on[st] {
			continue
		}
		cart := stepCart[st]
		o, _ := m.Observe(cart)
		views = append(views, check.OrderView{OrderID: o.OrderID, Obs: o, ForgeryTarget: forgery[cart]})
	}
	return check.Run{Seed: seed, Sim: s, History: eng.History(), Orders: views}
}

// forgedCapturedWebhook builds a payment.captured webhook for orderID with an
// invalid signature, as an attacker would forge it.
func forgedCapturedWebhook(orderID string) sim.WebhookEvent {
	raw, _ := json.Marshal(map[string]any{
		"event": sim.EvtPaymentCaptured,
		"payload": map[string]any{
			"payment": map[string]any{
				"entity": map[string]any{"id": "pay_forged000000", "order_id": orderID},
			},
		},
	})
	return sim.WebhookEvent{Name: sim.EvtPaymentCaptured, Raw: raw, Signature: "0000forgednotavalidsignature0000"}
}

// Detection is the result of running one app over the full battery.
type Detection struct {
	Spec       Spec
	Violations []check.Violation
	Detected   bool
	ExpectHit  bool
}

// RunApp runs one app at a seed and summarizes detection.
func RunApp(seed uint64, spec Spec) Detection {
	vs := check.Check(RunScenario(seed, spec))
	d := Detection{Spec: spec, Violations: vs, Detected: len(vs) > 0}
	for _, v := range vs {
		if v.Invariant == spec.Expect {
			d.ExpectHit = true
		}
	}
	return d
}

func (d Detection) String() string {
	return fmt.Sprintf("%-22s detected=%v expect=%s hit=%v violations=%d",
		d.Spec.Name, d.Detected, d.Spec.Expect, d.ExpectHit, len(d.Violations))
}

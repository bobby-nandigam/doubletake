package sim

import (
	"strings"
	"testing"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// happyPath runs order -> pay -> authorize -> capture -> full refund and returns
// the engine, simulator and recording sink.
func happyPath(seed uint64) (*core.Engine, *Simulator, *RecordingSink) {
	eng := core.New(seed)
	sink := &RecordingSink{}
	s := New(eng, DefaultConfig(), sink)

	o, _ := s.CreateOrder(50000, "INR", "rcpt#1")
	p, _ := s.CreatePayment(o.ID, "cust@upi")
	s.Authorize(p.ID)
	s.Capture(p.ID, 50000, "INR")
	s.CreateRefund(p.ID, 0, "") // full refund
	return eng, s, sink
}

func TestHappyPath(t *testing.T) {
	_, s, sink := happyPath(1)

	var oid, pid string
	for id := range s.orders {
		oid = id
	}
	for id := range s.payments {
		pid = id
	}
	if !strings.HasPrefix(oid, prefixOrder) || !strings.HasPrefix(pid, prefixPayment) {
		t.Fatalf("id prefixes wrong: order=%q payment=%q", oid, pid)
	}

	o, _ := s.Order(oid)
	if o.Status != OrderPaid || o.AmountPaid != 50000 || o.AmountDue != 0 {
		t.Fatalf("order not settled correctly: %+v", o)
	}
	p, _ := s.Payment(pid)
	if p.Status != PaymentRefunded || p.AmountRefunded != 50000 || !p.Captured {
		t.Fatalf("payment not fully refunded: %+v", p)
	}

	// Webhook ordering: authorized, captured, order.paid, refund.created, refund.processed.
	want := []string{EvtPaymentAuthd, EvtPaymentCaptured, EvtOrderPaid, EvtRefundCreated, EvtRefundProcessed}
	got := sink.Names()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("webhook order:\n got  %v\n want %v", got, want)
	}

	// Every delivered webhook must carry a valid signature over its raw body.
	for _, ev := range sink.Events {
		if !VerifyBody(s.Config().WebhookSecret, ev.Raw, ev.Signature) {
			t.Fatalf("webhook %s has an invalid signature", ev.Name)
		}
	}
}

// TestDeterminismWithSim is the M1 guarantee extended through the M2 simulator:
// the same seed driving the same scenario yields a byte-identical history.
func TestDeterminismWithSim(t *testing.T) {
	run := func() string {
		eng, _, _ := happyPath(0xABCDEF)
		return eng.History().Hash()
	}
	want := run()
	for i := 0; i < 50; i++ {
		if got := run(); got != want {
			t.Fatalf("run %d diverged: %s != %s", i, got, want)
		}
	}
}

// TestCollectExpiry verifies a created UPI payment that is never acted on fails
// automatically once the AuthTimeout elapses in virtual time.
func TestCollectExpiry(t *testing.T) {
	eng := core.New(1)
	s := New(eng, DefaultConfig(), nil)
	o, _ := s.CreateOrder(50000, "INR", "r")
	p, _ := s.CreatePayment(o.ID, "a@upi")

	eng.Advance(eng.Now().Add(s.Config().AuthTimeout - time.Second))
	if cur, _ := s.Payment(p.ID); cur.Status != PaymentCreated {
		t.Fatalf("payment failed too early: %q", cur.Status)
	}
	eng.Advance(eng.Now().Add(2 * time.Second))
	if cur, _ := s.Payment(p.ID); cur.Status != PaymentFailed {
		t.Fatalf("payment did not expire: %q", cur.Status)
	}
}

// TestCaptureWindowAutoRefund verifies an authorized-but-uncaptured payment is
// reversed when the capture window lapses (the late-auth auto-refund hazard).
func TestCaptureWindowAutoRefund(t *testing.T) {
	eng := core.New(1)
	s := New(eng, DefaultConfig(), nil)
	o, _ := s.CreateOrder(50000, "INR", "r")
	p, _ := s.CreatePayment(o.ID, "a@upi")
	s.Authorize(p.ID)

	eng.Advance(eng.Now().Add(s.Config().CaptureWindow + time.Minute))
	if cur, _ := s.Payment(p.ID); cur.Status != PaymentFailed {
		t.Fatalf("uncaptured authorization not auto-refunded: %q", cur.Status)
	}
	if s.CapturedAmount(p.ID) != 0 {
		t.Fatal("auto-refunded payment still counts as captured money")
	}
}

// TestDisputeLossClawback verifies a lost dispute claws back money and that the
// sim permits refund-then-dispute-loss (the hazard the checker's I4/I5 catch),
// i.e. the sim does not silently prevent the merchant's mistake.
func TestDisputeLossClawback(t *testing.T) {
	eng := core.New(1)
	s := New(eng, DefaultConfig(), nil)
	o, _ := s.CreateOrder(50000, "INR", "r")
	p, _ := s.CreatePayment(o.ID, "a@upi")
	s.Authorize(p.ID)
	s.Capture(p.ID, 50000, "INR")

	d, _ := s.RaiseDispute(p.ID, 0)
	if !s.DisputeOpenOn(p.ID) {
		t.Fatal("dispute not marked open")
	}
	// Sim must allow a refund even while a dispute is open (merchant's call).
	if _, e := s.CreateRefund(p.ID, 50000, ""); e != nil {
		t.Fatalf("refund during dispute wrongly blocked by sim: %v", e)
	}
	if _, e := s.ResolveDispute(d.ID, false); e != nil {
		t.Fatalf("resolve failed: %v", e)
	}
	if s.LostDisputeAmount(p.ID) != 50000 {
		t.Fatalf("lost dispute amount = %d, want 50000", s.LostDisputeAmount(p.ID))
	}
	// refund (50000) + lost dispute (50000) = 100000 > captured 50000: a real
	// double money-out the checker will flag against the merchant.
	if s.CapturedAmount(p.ID)+s.LostDisputeAmount(p.ID) <= s.CapturedAmount(p.ID) {
		t.Fatal("expected the refund+clawback hazard to be representable")
	}
}

package customer

import (
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// Session bundles the engine, simulator and merchant a customer program acts on.
// Programs schedule their steps on the engine, so the whole behaviour replays
// deterministically for a seed.
type Session struct {
	Eng *core.Engine
	Sim *sim.Simulator
	M   Merchant
	Cfg sim.Config
}

// NewSession builds a Session.
func NewSession(eng *core.Engine, s *sim.Simulator, m Merchant) *Session {
	return &Session{Eng: eng, Sim: s, M: m, Cfg: s.Config()}
}

// sig computes the checkout callback signature the merchant will verify.
func (s *Session) sig(orderID, paymentID string) string {
	return sim.PaymentSignature(s.Cfg.KeySecret, orderID, paymentID)
}

// succeedPayment models a successful auto-captured UPI payment (the common
// integration): create -> authorize -> capture. It returns the payment id.
func (s *Session) succeedPayment(orderID, vpa string) (string, error) {
	p, e := s.Sim.CreatePayment(orderID, vpa)
	if e != nil {
		return "", e
	}
	s.Sim.Authorize(p.ID)
	if _, e := s.Sim.Capture(p.ID, p.Amount, p.Currency); e != nil {
		return p.ID, e
	}
	return p.ID, nil
}

// DoubleTap: the customer taps "Pay" twice, so the merchant receives two
// identical success callbacks for one payment. A correct merchant fulfils once.
func (s *Session) DoubleTap(cart string, amount int64) {
	s.Eng.ScheduleAfter(0, "cust.double_tap", func(*core.Engine) {
		oid, err := s.M.Checkout(cart, amount)
		if err != nil {
			return
		}
		pid, _ := s.succeedPayment(oid, "cust@upi")
		sg := s.sig(oid, pid)
		s.M.PaymentCallback(oid, pid, sg)
		s.M.PaymentCallback(oid, pid, sg) // the second tap
	})
}

// CloseTab: the customer pays but closes the tab before the browser returns, so
// the merchant never gets a callback — only the webhook. A correct merchant
// fulfils from the webhook; a callback-only merchant orphans the order (I1).
func (s *Session) CloseTab(cart string, amount int64) {
	s.Eng.ScheduleAfter(0, "cust.close_tab", func(*core.Engine) {
		oid, err := s.M.Checkout(cart, amount)
		if err != nil {
			return
		}
		s.succeedPayment(oid, "cust@upi") // captured; no callback follows
	})
}

// RetryAfterFailure: the first attempt fails; the customer retries and succeeds.
// A correct merchant fulfils once, for the successful payment only.
func (s *Session) RetryAfterFailure(cart string, amount int64) {
	s.Eng.ScheduleAfter(0, "cust.retry.fail", func(*core.Engine) {
		oid, err := s.M.Checkout(cart, amount)
		if err != nil {
			return
		}
		if p, e := s.Sim.CreatePayment(oid, "cust@upi"); e == nil {
			s.Sim.Fail(p.ID, "BAD_REQUEST_PAYMENT_FAILED", "first attempt declined")
		}
		s.Eng.ScheduleAfter(30*time.Second, "cust.retry.success", func(*core.Engine) {
			pid, _ := s.succeedPayment(oid, "cust@upi")
			s.M.PaymentCallback(oid, pid, s.sig(oid, pid))
		})
	})
}

// SecondDevice: the customer scans the QR on two devices, so two payments are
// authorized for one order. One is captured; the other is left to the capture
// window, which auto-refunds it. The merchant must fulfil exactly once and must
// not count the auto-refunded authorization.
func (s *Session) SecondDevice(cart string, amount int64) {
	s.Eng.ScheduleAfter(0, "cust.second_device", func(*core.Engine) {
		oid, err := s.M.Checkout(cart, amount)
		if err != nil {
			return
		}
		p1, e1 := s.Sim.CreatePayment(oid, "dev1@upi")
		p2, e2 := s.Sim.CreatePayment(oid, "dev2@upi")
		if e1 == nil {
			s.Sim.Authorize(p1.ID)
		}
		if e2 == nil {
			s.Sim.Authorize(p2.ID)
		}
		if e1 == nil {
			if _, e := s.Sim.Capture(p1.ID, amount, s.Cfg.Currency); e == nil {
				s.M.PaymentCallback(oid, p1.ID, s.sig(oid, p1.ID))
			}
		}
		// p2 is left authorized; its capture window will auto-refund it when the
		// harness advances virtual time.
	})
}

// DisputeAfterRefund: a completed, fulfilled order is refunded, then a dispute
// is raised and lost — money leaves twice. Used to exercise I4/I5 in the
// checker (M4); the behaviour itself is a valid, reproducible generator.
func (s *Session) DisputeAfterRefund(cart string, amount int64) {
	s.Eng.ScheduleAfter(0, "cust.dispute_after_refund", func(*core.Engine) {
		oid, err := s.M.Checkout(cart, amount)
		if err != nil {
			return
		}
		pid, _ := s.succeedPayment(oid, "cust@upi")
		s.M.PaymentCallback(oid, pid, s.sig(oid, pid))
		s.Eng.ScheduleAfter(1*time.Hour, "cust.refund", func(*core.Engine) {
			s.Sim.CreateRefund(pid, 0, "")
			s.Eng.ScheduleAfter(24*time.Hour, "cust.dispute", func(*core.Engine) {
				if d, e := s.Sim.RaiseDispute(pid, 0); e == nil {
					s.Eng.ScheduleAfter(48*time.Hour, "cust.dispute.lost", func(*core.Engine) {
						s.Sim.ResolveDispute(d.ID, false)
					})
				}
			})
		})
	})
}

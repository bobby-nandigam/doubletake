package check

import (
	"testing"

	"github.com/bobby-nandigam/doubletake/internal/adapter"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// fixture builds an engine + simulator for constructing checker inputs.
func fixture() (*core.Engine, *sim.Simulator) {
	eng := core.New(1)
	return eng, sim.New(eng, sim.DefaultConfig(), nil)
}

// capture creates an order and takes it through to captured, returning ids.
func capture(s *sim.Simulator, amount int64) (orderID, paymentID string) {
	o, _ := s.CreateOrder(amount, "INR", "cart")
	p, _ := s.CreatePayment(o.ID, "c@upi")
	s.Authorize(p.ID)
	s.Capture(p.ID, amount, "INR")
	return o.ID, p.ID
}

func run(eng *core.Engine, s *sim.Simulator, orders ...OrderView) Run {
	return Run{Seed: 1, Sim: s, History: eng.History(), Orders: orders}
}

func has(vs []Violation, inv string) bool {
	for _, v := range vs {
		if v.Invariant == inv {
			return true
		}
	}
	return false
}

func only(t *testing.T, vs []Violation, want string) {
	t.Helper()
	if !has(vs, want) {
		t.Fatalf("expected a %s violation, got %+v", want, vs)
	}
}

func not(t *testing.T, vs []Violation, unwanted string) {
	t.Helper()
	if has(vs, unwanted) {
		t.Fatalf("unexpected %s violation in %+v", unwanted, vs)
	}
}

func obs(order string, fulfilled int, refund int64) adapter.Observation {
	return adapter.Observation{OrderID: order, FulfilledCount: fulfilled, RefundTotal: refund}
}

// I1: captured but not fulfilled -> orphan. Positive: captured and fulfilled.
func TestI1(t *testing.T) {
	eng, s := fixture()
	oid, _ := capture(s, 50000)

	not(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 0)})), "I1")
	only(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 0, 0)})), "I1")
}

// I2: fulfilled with zero captures -> free goods; two captures -> double charge.
func TestI2(t *testing.T) {
	eng, s := fixture()
	o, _ := s.CreateOrder(50000, "INR", "cart") // created, never captured

	// Fulfilled but nothing captured -> free goods.
	only(t, Check(run(eng, s, OrderView{OrderID: o.ID, Obs: obs(o.ID, 1, 0)})), "I2")

	// Double charge: two captured payments backing one fulfilled order. Build a
	// second independent sim where two payments on one order both capture is not
	// allowed, so simulate via two orders sharing a merchant order view is not
	// apt; instead construct directly.
	eng2 := core.New(2)
	s2 := sim.New(eng2, sim.DefaultConfig(), nil)
	o2, _ := s2.CreateOrder(50000, "INR", "cart")
	p1, _ := s2.CreatePayment(o2.ID, "a@upi")
	s2.Authorize(p1.ID)
	s2.Capture(p1.ID, 50000, "INR")
	// Force a second captured payment on the same order by bypassing the paid
	// guard: create on a fresh order, then relabel it onto o2 via the model by
	// pointing a second order view — simpler: a second payment cannot capture in
	// the sim, which is correct. Double-charge in reality spans two orders; the
	// checker counts captured payments per order, so we verify the >1 path with a
	// hand-built model instead.
	m := &model{
		sim: s2, history: eng2.History(),
		orderIDs:    []string{o2.ID},
		obs:         map[string]adapter.Observation{o2.ID: obs(o2.ID, 1, 0)},
		forgery:     map[string]bool{},
		capturedCnt: map[string]int{o2.ID: 2},
		captured:    map[string]int64{o2.ID: 100000},
		refunded:    map[string]int64{},
		lost:        map[string]int64{},
		payments:    map[string][]string{},
	}
	if v := m.I2(); len(v) == 0 || v[0].Name != "double charge" {
		t.Fatalf("expected double-charge I2, got %+v", v)
	}
}

// I3: fulfilled twice -> non-idempotent.
func TestI3(t *testing.T) {
	eng, s := fixture()
	oid, _ := capture(s, 50000)
	not(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 0)})), "I3")
	only(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 2, 0)})), "I3")
}

// I4: refund + lost dispute exceeds captured -> money loss.
func TestI4(t *testing.T) {
	eng, s := fixture()
	oid, pid := capture(s, 50000)
	s.CreateRefund(pid, 50000, "") // full refund
	// Positive so far: refunded==captured, no loss.
	not(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 50000)})), "I4")

	// Now lose a dispute on top of the full refund -> paid out twice.
	d, _ := s.RaiseDispute(pid, 50000)
	s.ResolveDispute(d.ID, false)
	only(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 50000)})), "I4")
}

// I5: refund issued while a dispute is open.
func TestI5(t *testing.T) {
	// Negative: refund BEFORE dispute -> no I5.
	eng, s := fixture()
	oid, pid := capture(s, 50000)
	s.CreateRefund(pid, 20000, "")
	d, _ := s.RaiseDispute(pid, 50000)
	s.ResolveDispute(d.ID, true)
	not(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 20000)})), "I5")

	// Positive: dispute open, THEN refund.
	eng2, s2 := fixture2()
	oid2, pid2 := capture(s2, 50000)
	s2.RaiseDispute(pid2, 50000) // open, unresolved
	s2.CreateRefund(pid2, 20000, "")
	only(t, Check(run(eng2, s2, OrderView{OrderID: oid2, Obs: obs(oid2, 1, 20000)})), "I5")
}

func fixture2() (*core.Engine, *sim.Simulator) {
	eng := core.New(9)
	return eng, sim.New(eng, sim.DefaultConfig(), nil)
}

// I6: acting on a forged webhook/callback.
func TestI6(t *testing.T) {
	eng, s := fixture()
	o, _ := s.CreateOrder(50000, "INR", "cart") // no real payment

	// Forgery target that the merchant ignored -> clean.
	not(t, Check(run(eng, s, OrderView{OrderID: o.ID, Obs: obs(o.ID, 0, 0), ForgeryTarget: true})), "I6")
	// Forgery target the merchant fulfilled -> I6.
	only(t, Check(run(eng, s, OrderView{OrderID: o.ID, Obs: obs(o.ID, 1, 0), ForgeryTarget: true})), "I6")
}

// I7: merchant view disagrees with sim ground truth.
func TestI7(t *testing.T) {
	eng, s := fixture()
	oid, _ := capture(s, 50000)
	not(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 0)})), "I7")
	// Captured in sim, but merchant never fulfilled -> divergence.
	only(t, Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 0, 0)})), "I7")
}

// A fully clean, consistent run yields no violations at all.
func TestCleanRunNoViolations(t *testing.T) {
	eng, s := fixture()
	oid, _ := capture(s, 50000)
	if vs := Check(run(eng, s, OrderView{OrderID: oid, Obs: obs(oid, 1, 0)})); len(vs) != 0 {
		t.Fatalf("clean run produced violations: %+v", vs)
	}
}

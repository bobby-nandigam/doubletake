// Package check holds the invariants that define a correct payment integration.
// Each invariant (I1–I7) is a named, documented function that inspects a
// completed run — the simulator's money/state ground truth, the merchant's own
// observed view of each order, and the full event history — and returns any
// violations. A run with zero violations is the only kind DOUBLETAKE calls
// correct.
//
// The checker reads money/state consistency, not HTTP status codes: that is the
// whole point. A merchant can return 200 to every request and still orphan an
// order or hand over goods twice; only comparing order state against money
// state catches it.
package check

import (
	"sort"

	"github.com/bobby-nandigam/doubletake/internal/adapter"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// Violation is a single invariant breach.
type Violation struct {
	Invariant string // "I1".."I7"
	Name      string // short human name
	OrderID   string
	PaymentID string
	Detail    string
}

// OrderView is what the harness observed about one order: the merchant's own
// Observation, and whether this order was a target of a signature-forgery probe
// (used by I6).
type OrderView struct {
	OrderID       string
	Obs           adapter.Observation
	ForgeryTarget bool
}

// Run is everything the checker needs about one completed scenario.
type Run struct {
	Seed    uint64
	Sim     *sim.Simulator
	History *core.History
	Orders  []OrderView
}

// model is the precomputed, cross-referenced view the invariants read from, so
// each invariant is a clean statement rather than a re-scan of raw maps.
type model struct {
	sim     *sim.Simulator
	history *core.History

	orderIDs    []string
	obs         map[string]adapter.Observation
	forgery     map[string]bool
	payments    map[string][]string // orderID -> payment ids (sorted)
	captured    map[string]int64    // orderID -> total captured money
	refunded    map[string]int64    // orderID -> total refunded money
	lost        map[string]int64    // orderID -> total lost to disputes
	capturedCnt map[string]int      // orderID -> number of captured payments
}

func newModel(r Run) *model {
	m := &model{
		sim:         r.Sim,
		history:     r.History,
		obs:         map[string]adapter.Observation{},
		forgery:     map[string]bool{},
		payments:    map[string][]string{},
		captured:    map[string]int64{},
		refunded:    map[string]int64{},
		lost:        map[string]int64{},
		capturedCnt: map[string]int{},
	}
	seen := map[string]bool{}
	for _, ov := range r.Orders {
		m.obs[ov.OrderID] = ov.Obs
		m.forgery[ov.OrderID] = ov.ForgeryTarget
		if !seen[ov.OrderID] {
			seen[ov.OrderID] = true
			m.orderIDs = append(m.orderIDs, ov.OrderID)
		}
	}
	// Group payments under their order and total the money facts.
	for _, pid := range r.Sim.PaymentIDs() {
		p, _ := r.Sim.Payment(pid)
		oid := p.OrderID
		if !seen[oid] {
			seen[oid] = true
			m.orderIDs = append(m.orderIDs, oid)
		}
		m.payments[oid] = append(m.payments[oid], pid)
		cap := r.Sim.CapturedAmount(pid)
		m.captured[oid] += cap
		if cap > 0 {
			m.capturedCnt[oid]++
		}
		m.refunded[oid] += p.AmountRefunded
		m.lost[oid] += r.Sim.LostDisputeAmount(pid)
	}
	for oid := range m.payments {
		sort.Strings(m.payments[oid])
	}
	sort.Strings(m.orderIDs)
	return m
}

// Check runs every invariant over the run and returns all violations, grouped
// by invariant (I1 first).
func Check(r Run) []Violation {
	m := newModel(r)
	var vs []Violation
	vs = append(vs, m.I1()...)
	vs = append(vs, m.I2()...)
	vs = append(vs, m.I3()...)
	vs = append(vs, m.I4()...)
	vs = append(vs, m.I5()...)
	vs = append(vs, m.I6()...)
	vs = append(vs, m.I7()...)
	return vs
}

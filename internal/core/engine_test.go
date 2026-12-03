package core

import (
	"testing"
	"time"
)

// TestClockMonotonic verifies the virtual clock only ever moves forward across
// dispatched events, regardless of the order events were scheduled in.
func TestClockMonotonic(t *testing.T) {
	e := New(1)
	// Schedule out of order on purpose.
	for _, d := range []time.Duration{300 * time.Millisecond, 50 * time.Millisecond, 200 * time.Millisecond, 50 * time.Millisecond} {
		e.ScheduleAfter(d, "x", func(*Engine) {})
	}
	var last Time = -1
	// Wrap Run by observing via history: each event writes a record at its time.
	e.Run()
	for _, r := range e.History().Records() {
		if r.At < last {
			t.Fatalf("clock went backwards: %s after %s", r.At, last)
		}
		last = r.At
	}
	if last != Time(300*time.Millisecond) {
		t.Fatalf("final instant = %s, want 300ms", last)
	}
}

// TestSameInstantFIFO verifies events scheduled for the identical instant fire
// in the order they were scheduled (the seq tiebreak).
func TestSameInstantFIFO(t *testing.T) {
	e := New(1)
	at := Time(100 * time.Millisecond)
	for i := 0; i < 5; i++ {
		id := i
		e.ScheduleAt(at, "tick", func(e *Engine) { e.Recordf("fired", "%d", id) })
	}
	e.Run()
	var order []string
	for _, r := range e.History().Records() {
		if r.Kind == "fired" {
			order = append(order, r.Detail)
		}
	}
	want := []string{"0", "1", "2", "3", "4"}
	if len(order) != len(want) {
		t.Fatalf("got %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("FIFO broken: got %v, want %v", order, want)
		}
	}
}

// TestScheduleInPastPanics verifies the clock cannot be rewound by a handler.
func TestScheduleInPastPanics(t *testing.T) {
	e := New(1)
	e.ScheduleAfter(100*time.Millisecond, "late", func(e *Engine) {
		defer func() {
			if recover() == nil {
				t.Error("expected panic scheduling in the past")
			}
		}()
		e.ScheduleAt(0, "past", func(*Engine) {})
	})
	e.Run()
}

// TestRunTwicePanics verifies an Engine is single-use.
func TestRunTwicePanics(t *testing.T) {
	e := New(1)
	e.Run()
	defer func() {
		if recover() == nil {
			t.Error("expected panic on second Run")
		}
	}()
	e.Run()
}

// TestAdvanceDrainsDueEvents verifies Advance fires only events at or before the
// target instant, leaves later ones queued, and lands the clock exactly on the
// target.
func TestAdvanceDrainsDueEvents(t *testing.T) {
	e := New(1)
	for _, d := range []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond} {
		dd := d
		e.ScheduleAfter(dd, "e", func(e *Engine) { e.Recordf("fired", "%s", dd) })
	}
	e.Advance(Time(25 * time.Millisecond))
	fired := 0
	for _, r := range e.History().Records() {
		if r.Kind == "fired" {
			fired++
		}
	}
	if fired != 2 {
		t.Fatalf("after Advance(25ms): fired %d events, want 2", fired)
	}
	if e.Now() != Time(25*time.Millisecond) {
		t.Fatalf("clock = %s, want 25ms", e.Now())
	}
	if e.Pending() != 1 {
		t.Fatalf("pending = %d, want 1 (the 50ms event)", e.Pending())
	}
	e.Advance(Time(100 * time.Millisecond))
	if e.Pending() != 0 {
		t.Fatalf("pending = %d after draining, want 0", e.Pending())
	}
}

// TestNestedScheduling verifies an event can schedule a later event and it runs.
func TestNestedScheduling(t *testing.T) {
	e := New(1)
	e.ScheduleAfter(10*time.Millisecond, "a", func(e *Engine) {
		e.Record("a", "")
		e.ScheduleAfter(10*time.Millisecond, "b", func(e *Engine) {
			e.Record("b", "")
		})
	})
	e.Run()
	hasB := false
	for _, r := range e.History().Records() {
		if r.Kind == "b" {
			hasB = true
		}
	}
	if !hasB {
		t.Fatal("nested event b never fired")
	}
	if e.Now() != Time(20*time.Millisecond) {
		t.Fatalf("final time = %s, want 20ms", e.Now())
	}
}

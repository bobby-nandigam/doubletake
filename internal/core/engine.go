package core

import (
	"fmt"
	"math/rand/v2"
	"time"
)

// maxEvents caps a run so a buggy scenario that schedules events forever fails
// loudly instead of hanging. It is deliberately high; real scenarios are tiny.
const maxEvents = 10_000_000

// Engine is the deterministic simulation world: a virtual clock, a seeded RNG
// with named sub-streams, a discrete-event scheduler, and an append-only
// history. Everything that later milestones build — the Razorpay simulator,
// fault injector, customer programs and checker — runs on top of one Engine.
//
// An Engine is single-threaded: Run dispatches events one at a time on the
// calling goroutine. Handlers must never start goroutines, read the wall clock,
// or use package-global randomness, or determinism is lost.
type Engine struct {
	seed    uint64
	now     Time
	sched   scheduler
	hist    History
	rng     *RNG
	streams map[string]*rand.Rand
	recSeq  uint64 // next history Seq to hand out
	ran     bool   // Run has been called (Run is single-use)
	nDisp   int    // events dispatched so far (shared cap across Run/Advance)
}

// New returns a fresh Engine seeded by seed, with the clock at the epoch.
func New(seed uint64) *Engine {
	return &Engine{
		seed:    seed,
		rng:     NewRNG(seed),
		streams: make(map[string]*rand.Rand),
	}
}

// Seed reports the seed this Engine was built from.
func (e *Engine) Seed() uint64 { return e.seed }

// Now returns the current virtual instant.
func (e *Engine) Now() Time { return e.now }

// History returns the run's append-only log.
func (e *Engine) History() *History { return &e.hist }

// Stream returns the named deterministic random sub-stream, creating and
// caching it on first use. Draw all randomness from here — see RNG for why the
// streams are independent.
func (e *Engine) Stream(name string) *rand.Rand {
	if r, ok := e.streams[name]; ok {
		return r
	}
	r := e.rng.stream(name)
	e.streams[name] = r
	return r
}

// ScheduleAt enqueues run to fire at the absolute instant at, which must not be
// in the past. kind is a short tag recorded on the timeline when the event
// fires.
func (e *Engine) ScheduleAt(at Time, kind string, run func(*Engine)) {
	if at < e.now {
		panic(fmt.Sprintf("core: scheduling %q in the past (at=%s now=%s)", kind, at, e.now))
	}
	e.sched.push(at, kind, run)
}

// ScheduleAfter enqueues run to fire d from now. A zero or negative delay fires
// at the current instant, after already-queued events for this instant.
func (e *Engine) ScheduleAfter(d time.Duration, kind string, run func(*Engine)) {
	if d < 0 {
		d = 0
	}
	e.ScheduleAt(e.now.Add(d), kind, run)
}

// Record appends a fact to the history at the current instant. Detail must be a
// deterministic string (no pointers, map ordering or wall-clock values).
func (e *Engine) Record(kind, detail string) {
	e.hist.Append(Record{At: e.now, Seq: e.recSeq, Kind: kind, Detail: detail})
	e.recSeq++
}

// Recordf is Record with fmt.Sprintf formatting for the detail.
func (e *Engine) Recordf(kind, format string, args ...any) {
	e.Record(kind, fmt.Sprintf(format, args...))
}

// dispatch advances the clock to ev's instant, records the event, and runs its
// handler. It is the single chokepoint through which both Run and Advance fire
// events, so clock-monotonicity and the event cap hold whichever driver is used.
func (e *Engine) dispatch(ev *event) {
	if ev.at < e.now {
		// Unreachable given the ScheduleAt guard, but assert the invariant.
		panic(fmt.Sprintf("core: virtual clock went backwards (%s -> %s)", e.now, ev.at))
	}
	e.now = ev.at
	e.Record("event:"+ev.kind, "")
	ev.run(e)
	e.nDisp++
	if e.nDisp > maxEvents {
		panic(fmt.Sprintf("core: event cap (%d) exceeded — scenario may not terminate", maxEvents))
	}
}

// Run dispatches events in (time, seq) order until the queue drains, advancing
// the virtual clock to each event's instant. Each dispatch writes an
// "event:<kind>" record before the handler runs, so the history is a complete
// ground-truth trace. Run may be called only once per Engine; it is the driver
// for self-contained scenarios (tests, the checker, the shrinker). For an
// externally-paced driver (the HTTP server), use Advance instead.
func (e *Engine) Run() {
	if e.ran {
		panic("core: Engine.Run called twice")
	}
	e.ran = true
	for {
		ev, ok := e.sched.pop()
		if !ok {
			break
		}
		e.dispatch(ev)
	}
}

// Advance dispatches every event scheduled at or before instant to, in
// (time, seq) order, then stops with the clock at to (even if no event landed
// exactly there). Events scheduled strictly after to are left queued. Advance
// may be called repeatedly with non-decreasing to, letting an external loop —
// the Razorpay HTTP server draining due timers between requests — step virtual
// time forward deterministically. Do not mix with Run.
func (e *Engine) Advance(to Time) {
	if to < e.now {
		panic(fmt.Sprintf("core: Advance to the past (to=%s now=%s)", to, e.now))
	}
	for {
		ev, ok := e.sched.peek()
		if !ok || ev.at > to {
			break
		}
		e.sched.pop()
		e.dispatch(ev)
	}
	e.now = to
}

// Pending reports how many events remain queued. Mainly useful in tests.
func (e *Engine) Pending() int { return e.sched.len() }

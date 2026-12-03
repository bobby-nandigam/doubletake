package fault

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// Decision records one fault decision point and what was chosen there. The ID is
// stable across replays of a seed (it is "<kind>#<n>", numbered per kind in
// dispatch order), which is what lets the shrinker refer to and disable a
// specific fault.
type Decision struct {
	ID      string // e.g. "webhook#3", "api#7"
	Kind    string // the fault applied, or "none"
	Applied bool
	Detail  string
}

// Plan is the ordered log of every fault decision made during a run. It is the
// reproducible record the shrinker shrinks.
type Plan struct {
	Decisions []Decision
}

// Applied returns the IDs of decision points where a fault actually fired.
func (p *Plan) Applied() []string {
	var out []string
	for _, d := range p.Decisions {
		if d.Applied {
			out = append(out, d.ID)
		}
	}
	return out
}

// Injector makes deterministic fault decisions from a seeded RNG stream and a
// Policy, records them into a Plan, and honours a disable set.
//
// The invariant that makes shrinking stable: at every decision point the
// injector consumes the *same* random draws regardless of whether the point is
// disabled — it only overrides the outcome to "none" when disabled. So turning
// one fault off never shifts the randomness seen by any other decision point.
type Injector struct {
	eng     *core.Engine
	pol     Policy
	rng     *rand.Rand
	plan    Plan
	disable map[string]bool
	counts  map[string]int
}

// NewInjector builds an Injector drawing from the engine's "fault" stream.
func NewInjector(eng *core.Engine, pol Policy) *Injector {
	return &Injector{
		eng:     eng,
		pol:     pol,
		rng:     eng.Stream("fault"),
		disable: map[string]bool{},
		counts:  map[string]int{},
	}
}

// Plan returns the decisions recorded so far.
func (i *Injector) Plan() *Plan { return &i.plan }

// Disable switches off the fault at the given decision ID for subsequent runs
// (used by the shrinker). Call before the run begins.
func (i *Injector) Disable(ids ...string) {
	for _, id := range ids {
		i.disable[id] = true
	}
}

func (i *Injector) nextID(kind string) string {
	n := i.counts[kind]
	i.counts[kind]++
	return fmt.Sprintf("%s#%d", kind, n)
}

// WebhookOutcome is what should happen to one webhook delivery.
type WebhookOutcome struct {
	Drop      bool
	Duplicate bool
	Delay     time.Duration // 0 = deliver immediately
	id        string
}

// Webhook decides the fate of one webhook delivery. It always draws three
// uniforms and one delay sample so the stream stays aligned whether or not this
// point is disabled.
func (i *Injector) Webhook() WebhookOutcome {
	id := i.nextID("webhook")
	drop := i.rng.Float64()
	dup := i.rng.Float64()
	del := i.rng.Float64()
	delAmt := time.Duration(i.rng.Int64N(int64(max1(i.pol.WebhookDelayMax)) + 1))

	out := WebhookOutcome{id: id}
	if i.disable[id] {
		i.record(id, "none", false, "disabled")
		return out
	}
	switch {
	case drop < i.pol.WebhookDrop:
		out.Drop = true
		i.record(id, "webhook.drop", true, "")
	case dup < i.pol.WebhookDuplicate:
		out.Duplicate = true
		i.record(id, "webhook.duplicate", true, "")
	case del < i.pol.WebhookDelay:
		out.Delay = delAmt
		i.record(id, "webhook.delay", true, delAmt.String())
	default:
		i.record(id, "none", false, "")
	}
	return out
}

// APIOutcome is what should happen to one mutating API call.
type APIOutcome struct {
	Error         bool          // return 5xx without committing
	CommitTimeout bool          // commit, then make the client see a timeout
	Slow          time.Duration // added latency before responding
	id            string
}

// API decides the fate of one mutating API request.
func (i *Injector) API() APIOutcome {
	id := i.nextID("api")
	e := i.rng.Float64()
	ct := i.rng.Float64()
	sl := i.rng.Float64()
	slAmt := time.Duration(i.rng.Int64N(int64(max1(i.pol.APISlowMax)) + 1))

	out := APIOutcome{id: id}
	if i.disable[id] {
		i.record(id, "none", false, "disabled")
		return out
	}
	switch {
	case e < i.pol.APIError:
		out.Error = true
		i.record(id, "api.error", true, "")
	case ct < i.pol.CommitTimeout:
		out.CommitTimeout = true
		i.record(id, "api.commit_timeout", true, "")
	case sl < i.pol.APISlow:
		out.Slow = slAmt
		i.record(id, "api.slow", true, slAmt.String())
	default:
		i.record(id, "none", false, "")
	}
	return out
}

func (i *Injector) record(id, kind string, applied bool, detail string) {
	i.plan.Decisions = append(i.plan.Decisions, Decision{ID: id, Kind: kind, Applied: applied, Detail: detail})
	if applied {
		i.eng.Recordf("fault", "%s %s %s", id, kind, detail)
	}
}

// max1 avoids a zero/negative bound for Int64N when a *Max duration is unset.
func max1(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Millisecond
	}
	return d
}

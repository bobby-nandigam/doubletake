package shrink

import (
	"github.com/bobby-nandigam/doubletake/internal/check"
	"github.com/bobby-nandigam/doubletake/internal/zoo"
)

// Minimal is a shrunk failing scenario: the smallest set of steps that still
// trips the target invariant, with a short timeline and the surviving violation.
type Minimal struct {
	Seed      uint64
	Spec      zoo.Spec
	Steps     []string
	Invariant string
	Violation check.Violation
	Timeline  string
	FullSteps int // how many steps the original failing scenario had
}

// Shrink runs the full battery against the app, and if it fails, delta-debugs
// the step set down to a minimal reproducer of the same invariant. The second
// return is false when the full scenario does not fail (nothing to shrink).
func Shrink(seed uint64, spec zoo.Spec) (Minimal, bool) {
	full := check.Check(zoo.RunSteps(seed, spec, zoo.AllSteps()))
	target, ok := pick(full, spec.Expect)
	if !ok {
		return Minimal{}, false
	}
	inv := target.Invariant

	// The failure predicate: this subset still produces a violation of inv.
	test := func(steps []string) bool {
		if len(steps) == 0 {
			return false
		}
		return hasInv(check.Check(zoo.RunSteps(seed, spec, steps)), inv)
	}

	minSteps := ddmin(zoo.AllSteps(), test)

	run := zoo.RunSteps(seed, spec, minSteps)
	v, _ := pick(check.Check(run), inv)
	return Minimal{
		Seed:      seed,
		Spec:      spec,
		Steps:     minSteps,
		Invariant: inv,
		Violation: v,
		Timeline:  run.History.Dump(),
		FullSteps: len(zoo.AllSteps()),
	}, true
}

// pick returns a violation, preferring one whose invariant equals prefer; if
// prefer is empty or absent it returns the first violation.
func pick(vs []check.Violation, prefer string) (check.Violation, bool) {
	if len(vs) == 0 {
		return check.Violation{}, false
	}
	if prefer != "" {
		for _, v := range vs {
			if v.Invariant == prefer {
				return v, true
			}
		}
	}
	return vs[0], true
}

func hasInv(vs []check.Violation, inv string) bool {
	for _, v := range vs {
		if v.Invariant == inv {
			return true
		}
	}
	return false
}

package zoo

import "testing"

// TestCorrectControlsStayClean is the false-positive guard: the correct apps
// must produce zero violations across many seeds. A single violation here would
// mean DOUBLETAKE cries wolf.
func TestCorrectControlsStayClean(t *testing.T) {
	for _, spec := range Catalog() {
		if spec.Expect != "" {
			continue
		}
		for seed := uint64(0); seed < 50; seed++ {
			d := RunApp(seed, spec)
			if d.Detected {
				t.Fatalf("correct app %q flagged at seed %d: %+v", spec.Name, seed, d.Violations)
			}
		}
	}
}

// TestBuggyAppsDetected is the true-positive guard: every buggy app must be
// caught, and specifically on the invariant it was designed to break.
func TestBuggyAppsDetected(t *testing.T) {
	for _, spec := range Catalog() {
		if spec.Expect == "" {
			continue
		}
		t.Run(spec.Name, func(t *testing.T) {
			d := RunApp(1, spec)
			if !d.Detected {
				t.Fatalf("buggy app %q (%s) not detected at all", spec.Name, spec.Bug)
			}
			if !d.ExpectHit {
				t.Fatalf("buggy app %q detected but not on expected %s; got %+v", spec.Name, spec.Expect, d.Violations)
			}
		})
	}
}

// TestScenarioDeterministic verifies a scenario replays to an identical history.
func TestScenarioDeterministic(t *testing.T) {
	for _, spec := range Catalog() {
		a := RunScenario(7, spec).History.Hash()
		b := RunScenario(7, spec).History.Hash()
		if a != b {
			t.Fatalf("app %q non-deterministic", spec.Name)
		}
	}
}

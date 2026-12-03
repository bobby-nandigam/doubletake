package core

import "testing"

// TestDeterminism_SameSeed100x is the headline M1 guarantee: the same seed,
// replayed many times, produces a byte-identical history.
func TestDeterminism_SameSeed100x(t *testing.T) {
	const seed = 0xD00B1E
	want := RunDemo(seed).History().Hash()
	for i := 0; i < 100; i++ {
		got := RunDemo(seed).History().Hash()
		if got != want {
			t.Fatalf("run %d diverged: got %s want %s", i, got, want)
		}
	}
}

// TestDeterminism_DistinctSeeds checks the scenario is actually seed-sensitive —
// a constant hash would pass the test above while hiding a broken RNG.
func TestDeterminism_DistinctSeeds(t *testing.T) {
	seen := map[string]uint64{}
	for seed := uint64(0); seed < 50; seed++ {
		h := RunDemo(seed).History().Hash()
		if other, dup := seen[h]; dup {
			t.Fatalf("seeds %d and %d produced identical histories (hash %s) — RNG not seed-sensitive",
				other, seed, h)
		}
		seen[h] = seed
	}
}

// TestDeterminism_NonEmpty guards against the scenario silently doing nothing,
// which would make the determinism test vacuous.
func TestDeterminism_NonEmpty(t *testing.T) {
	e := RunDemo(1)
	if e.History().Len() == 0 {
		t.Fatal("demo produced an empty history")
	}
}

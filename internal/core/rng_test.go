package core

import "testing"

// TestRNGReproducible verifies the same seed + stream name yields the same draws.
func TestRNGReproducible(t *testing.T) {
	draw := func() []uint64 {
		e := New(42)
		r := e.Stream("customer")
		out := make([]uint64, 8)
		for i := range out {
			out[i] = r.Uint64()
		}
		return out
	}
	a, b := draw(), draw()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("draw %d differs: %d vs %d", i, a[i], b[i])
		}
	}
}

// TestRNGStreamCached verifies repeated Stream(name) returns one advancing
// generator, not a fresh one each call.
func TestRNGStreamCached(t *testing.T) {
	e := New(42)
	first := e.Stream("x").Uint64()
	second := e.Stream("x").Uint64() // same generator, should advance
	if first == second {
		t.Fatal("Stream returned a reset generator; draws did not advance")
	}
}

// TestRNGStreamsIndependent verifies two differently-named streams are not the
// same sequence. This is the property that lets us add fault types later
// without perturbing existing streams for a given seed.
func TestRNGStreamsIndependent(t *testing.T) {
	e := New(42)
	c := e.Stream("customer")
	n := e.Stream("network")
	same := 0
	const draws = 32
	for i := 0; i < draws; i++ {
		if c.Uint64() == n.Uint64() {
			same++
		}
	}
	if same == draws {
		t.Fatal("two named streams produced identical sequences")
	}
}

// TestRNGSeedSensitive verifies different seeds give different first draws for
// the same stream.
func TestRNGSeedSensitive(t *testing.T) {
	seen := map[uint64]bool{}
	for s := uint64(0); s < 64; s++ {
		v := New(s).Stream("customer").Uint64()
		if seen[v] {
			t.Fatalf("seed %d collided on first draw %d", s, v)
		}
		seen[v] = true
	}
}

package core

import "math/rand/v2"

// RNG is the simulation's single source of randomness. All stochastic choices —
// fault injection, customer behaviour, network timing — must draw from a stream
// obtained here, never from the global math/rand or the wall clock.
//
// Named sub-streams (see Stream) are the key design choice: each named stream is
// seeded independently from (rootSeed, name). This means adding or removing a
// fault type in a later milestone does not shift the random draws seen by the
// customer or network streams for the same seed, so historical seeds stay
// meaningful as the tool grows. See DECISIONS.md D-003.
type RNG struct {
	seed uint64
}

// NewRNG returns a root RNG for the given seed.
func NewRNG(seed uint64) *RNG { return &RNG{seed: seed} }

// stream constructs the deterministic generator for a named sub-stream. Engine
// caches the result so repeated lookups of the same name share one generator
// (and thus one advancing position).
func (r *RNG) stream(name string) *rand.Rand {
	lo := splitmix64(r.seed ^ fnv1a64(name))
	hi := splitmix64(lo + 0x9E3779B97F4A7C15)
	return rand.New(rand.NewPCG(lo, hi))
}

// splitmix64 is a well-known finalizer used to derive well-distributed seeds
// from a counter-like input. It is deterministic and version-stable.
func splitmix64(x uint64) uint64 {
	x += 0x9E3779B97F4A7C15
	x = (x ^ (x >> 30)) * 0xBF58476D1CE4E5B9
	x = (x ^ (x >> 27)) * 0x94D049BB133111EB
	return x ^ (x >> 31)
}

// fnv1a64 is the 64-bit FNV-1a hash of s. Used only to fold a stream name into
// a seed; its stability across Go versions is guaranteed by the fixed constants.
func fnv1a64(s string) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	h := uint64(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return h
}

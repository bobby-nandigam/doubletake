package core

import "testing"

// TestHashStable verifies equal histories hash equal and a single changed field
// changes the hash.
func TestHashStable(t *testing.T) {
	build := func(detail string) *History {
		h := &History{}
		h.Append(Record{At: 1, Seq: 0, Kind: "a", Detail: "x"})
		h.Append(Record{At: 2, Seq: 1, Kind: "b", Detail: detail})
		return h
	}
	if build("y").Hash() != build("y").Hash() {
		t.Fatal("identical histories hashed differently")
	}
	if build("y").Hash() == build("z").Hash() {
		t.Fatal("different detail produced same hash")
	}
}

// TestHashFieldBoundary is the injection/ambiguity guard: because every
// variable-length field is length-prefixed, moving a boundary between Kind and
// Detail must change the hash even though the concatenated bytes are equal.
func TestHashFieldBoundary(t *testing.T) {
	h1 := &History{}
	h1.Append(Record{Kind: "ab", Detail: "c"})
	h2 := &History{}
	h2.Append(Record{Kind: "a", Detail: "bc"})
	if h1.Hash() == h2.Hash() {
		t.Fatal("field boundary ambiguity: 'ab'+'c' collided with 'a'+'bc'")
	}
}

// TestEmptyHistoryHash verifies an empty history has a stable, well-defined hash
// (not a panic or empty string).
func TestEmptyHistoryHash(t *testing.T) {
	a := (&History{}).Hash()
	b := (&History{}).Hash()
	if a == "" || a != b {
		t.Fatalf("empty-history hash unstable: %q vs %q", a, b)
	}
}

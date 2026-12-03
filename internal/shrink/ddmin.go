// Package shrink reduces a failing scenario to a minimal one that still fails,
// by delta-debugging the set of scenario steps, and emits a regression artifact
// (a Go test and a language-agnostic YAML scenario) from the result. A big
// chaotic failure is hard to act on; a one-step failure with a short timeline is
// a bug report.
package shrink

// ddmin returns a 1-minimal subset of items for which test still returns true,
// using Zeller & Hildebrand's delta-debugging minimization. test(subset) must
// report whether that subset still reproduces the failure. The algorithm calls
// test O(n^2) times in the worst case but usually far fewer; our scenarios are
// tiny, so this is instant.
func ddmin(items []string, test func([]string) bool) []string {
	set := append([]string(nil), items...)
	n := 2
	for len(set) >= 2 {
		chunks := split(set, n)
		reduced := false

		// Try removing each chunk (test the complement).
		for i := range chunks {
			comp := complement(set, chunks[i])
			if len(comp) > 0 && test(comp) {
				set = comp
				n = maxInt(n-1, 2)
				reduced = true
				break
			}
		}
		if reduced {
			continue
		}

		// Try narrowing to each chunk alone.
		for i := range chunks {
			if len(chunks[i]) > 0 && test(chunks[i]) {
				set = chunks[i]
				n = 2
				reduced = true
				break
			}
		}
		if reduced {
			continue
		}

		if n >= len(set) {
			break
		}
		n = minInt(len(set), 2*n)
	}
	return set
}

// split partitions items into n roughly-equal contiguous chunks.
func split(items []string, n int) [][]string {
	if n > len(items) {
		n = len(items)
	}
	chunks := make([][]string, 0, n)
	size := len(items) / n
	rem := len(items) % n
	start := 0
	for i := 0; i < n; i++ {
		end := start + size
		if i < rem {
			end++
		}
		chunks = append(chunks, items[start:end])
		start = end
	}
	return chunks
}

// complement returns items with the elements of chunk removed (by identity of
// value; scenario step names are unique).
func complement(items, chunk []string) []string {
	drop := map[string]bool{}
	for _, c := range chunk {
		drop[c] = true
	}
	var out []string
	for _, it := range items {
		if !drop[it] {
			out = append(out, it)
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

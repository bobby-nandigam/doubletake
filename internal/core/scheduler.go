package core

import "container/heap"

// event is a single scheduled action. It is dispatched when virtual time
// reaches at. seq is a monotonic tiebreaker assigned at schedule time so that
// events sharing an instant fire in a fixed (FIFO) order — see DECISIONS.md
// D-002. run executes the action and may schedule further events.
type event struct {
	at   Time
	seq  uint64
	kind string
	run  func(*Engine)
}

// eventHeap is a min-heap ordered by (at, seq), giving a *total* order over
// events that is independent of map iteration, goroutines or insertion races.
type eventHeap []*event

func (h eventHeap) Len() int { return len(h) }

func (h eventHeap) Less(i, j int) bool {
	if h[i].at != h[j].at {
		return h[i].at < h[j].at
	}
	return h[i].seq < h[j].seq
}

func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *eventHeap) Push(x any) { *h = append(*h, x.(*event)) }

func (h *eventHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil // avoid leaking the popped event
	*h = old[:n-1]
	return e
}

// scheduler is the deterministic discrete-event queue. It is single-threaded by
// contract: all mutation happens inside Engine.Run on one goroutine.
type scheduler struct {
	h   eventHeap
	seq uint64 // next tiebreaker to hand out
}

// push enqueues an event to fire at instant at.
func (s *scheduler) push(at Time, kind string, run func(*Engine)) {
	heap.Push(&s.h, &event{at: at, seq: s.seq, kind: kind, run: run})
	s.seq++
}

// pop removes and returns the earliest event, or ok=false when the queue is
// empty.
func (s *scheduler) pop() (*event, bool) {
	if s.h.Len() == 0 {
		return nil, false
	}
	return heap.Pop(&s.h).(*event), true
}

// peek returns the earliest event without removing it.
func (s *scheduler) peek() (*event, bool) {
	if s.h.Len() == 0 {
		return nil, false
	}
	return s.h[0], true
}

func (s *scheduler) len() int { return s.h.Len() }

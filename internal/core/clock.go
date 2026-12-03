package core

import "time"

// Time is virtual (logical) time, measured in nanoseconds since the simulation
// epoch (0). It never derives from the wall clock: time advances only when the
// scheduler dispatches an event. This is the first pillar of determinism — two
// runs of the same seed see exactly the same sequence of instants.
type Time int64

// Add returns the instant d after t.
func (t Time) Add(d time.Duration) Time { return t + Time(d) }

// Sub returns the signed duration from o to t.
func (t Time) Sub(o Time) time.Duration { return time.Duration(t - o) }

// String renders the instant relative to the epoch, e.g. "1.250s".
func (t Time) String() string { return time.Duration(t).String() }

# DECISIONS

Every semantic assumption DOUBLETAKE makes — about its own core model and
(from M2) about Razorpay/UPI behaviour — is recorded here with its rationale and,
where it concerns an external system, a documentation link. If a decision is an
unverified guess, it says so.

## Core model (M1)

### D-001 — Virtual time, never wall time
Simulation time is logical, measured in nanoseconds from a fixed epoch (0), and
advances **only** when the scheduler dispatches an event. No part of the
simulation may read the wall clock. **Why:** wall-clock reads make a run depend
on how fast the machine is, which destroys reproducibility. **Implication:**
"slow response" and "delay" faults (M3) are modelled by scheduling the response
event later in virtual time, not by sleeping.

### D-002 — Total event order via (time, seq)
The scheduler is a min-heap keyed by `(at, seq)`, where `seq` is a monotonic
counter assigned at schedule time. Events at the same instant fire in the order
they were scheduled (FIFO). **Why:** a heap keyed on time alone leaves ties
resolved by heap internals, which is an implementation detail and can vary;
a total order makes dispatch independent of insertion races and Go-runtime
behaviour. **Implication:** "reorder" faults (M3) must reorder explicitly by
scheduling at adjusted instants, not rely on queue quirks.

### D-003 — Independent named RNG sub-streams
All randomness comes from `Engine.Stream(name)`. Each named stream is seeded
independently from `(rootSeed, name)` using FNV-1a over the name folded through
splitmix64. **Why:** if one global stream fed every consumer, adding a new fault
type would shift every subsequent draw and silently change what an old seed
does. Independent streams keep historical seeds meaningful as the tool grows,
and let the shrinker (M5) disable a fault category without perturbing customer
timing. **Risk:** callers must use a stable stream name per concern; renaming a
stream changes its sequence.

### D-004 — Canonical, length-prefixed history hash
A run's identity is `SHA-256` over a canonical encoding of its history: record
count, then for each record `At`, `Seq`, length-prefixed `Kind`, length-prefixed
`Detail`, all big-endian. **Why:** length-prefixing removes field-boundary
ambiguity (so `Kind="ab",Detail="c"` ≠ `Kind="a",Detail="bc"`); fixed field
order and integer encoding make the hash a pure function of the record sequence.
Equal hash ⇔ byte-identical history. **Implication:** nothing non-deterministic
(pointers, map iteration order, floats formatted locale-dependently, wall-clock
values) may enter a `Record`.

### D-005 — Single-threaded engine
`Engine.Run` dispatches events one at a time on one goroutine; handlers must not
start goroutines. **Why:** concurrency is the classic source of non-reproducible
execution. Payment concurrency (double-taps, two devices, racing webhooks) is
modelled as *interleaved events in virtual time*, not OS threads — which is both
deterministic and a more faithful model of what the merchant server actually
sees.

### D-006 — Go `math/rand/v2` PCG as the PRNG
Sub-streams use `math/rand/v2`'s PCG source. **Why:** it is a documented,
version-stable algorithm in the standard library, needs no dependency, and is
seedable with two `uint64`s. **Risk:** reproducibility is guaranteed across
machines for a given Go release line; a future Go that changed PCG output would
change hashes. If this ever bites, vendor a fixed PCG implementation. Tracked,
not yet mitigated.

## Simulator / HTTP (M2)

### D-007 — Entity IDs: prefix + 14-char token
IDs mirror Razorpay's observable shape (`order_`, `pay_`, `rfnd_`, `disp_` +
14 base-62 chars) from a dedicated `ids` RNG sub-stream. **Why:** merchant code
stores, logs and pattern-matches IDs; the shape must look real, while staying
deterministic and independent of other randomness. **Unverified:** the exact
token length/alphabet are approximated from observed IDs, not a documented spec;
to be confirmed against test mode in M6.

### D-008 — Determinism under a real HTTP server
The server serializes every operation under one mutex, advances virtual time
only through `POST /_sim/advance`, and delivers webhooks to the merchant
*after* releasing the lock (buffered per operation). **Why:** real sockets and
many handler goroutines would otherwise reorder state mutations and could
deadlock when a merchant calls back during webhook delivery. This keeps the
single-threaded, virtual-time model (D-001, D-005) intact end to end.

### D-009 — Full capture only in v1
`Capture` requires `amount` and `currency` to equal the authorized payment;
partial capture is rejected. **Why:** UPI payments are overwhelmingly full
capture, and partial capture multiplies the state space. **Non-goal for v1;**
tracked for a later version and listed in FIDELITY.md.

## Cross-process HTTP harness

### D-024 — Cross-language proof via dependency-free apps + env switches
The Python and Node reference merchants use only their standard libraries and
take their behaviour from environment variables (`VERIFY_WEBHOOK`,
`IDEMPOTENT`, `FULFIL_ON_WEBHOOK`), so one small app is both the correct control
and each buggy variant. **Why:** no `pip`/`npm` install is needed (the harness
runs anywhere Go + python3/node exist), and running the *same* behaviour switch
across languages shows a violation is a property of the integration logic, not
of Go. The Go test skips a language whose interpreter is absent rather than
failing. Scenario timing stays deterministic because capture blocks until the
sim has synchronously POSTed its webhooks to the merchant.

## Shrinker (M5)

### D-022 — Shrink by delta-debugging the step set, against the same invariant
On a violation the shrinker runs ddmin over the scenario's steps, with the
failure predicate "a violation of the *same* invariant still fires". **Why:**
minimizing against "any failure" could drift to a different bug; pinning the
invariant keeps the reproducer about the bug we found. The result is 1-minimal
(removing any remaining step stops the failure), verified in tests.

### D-023 — Emit both a Go test and a language-agnostic YAML scenario
The shrinker outputs a compilable Go regression test *and* a YAML scenario
(seed, app switches, minimal steps, expected invariant). **Why:** the Go test
guards this repo; the YAML lets any language's harness replay the same minimal
case, which matters once cross-language apps and the fix-agent exist.

## Checker & bug zoo (M4)

### D-019 — Invariants compare money state to order state, not HTTP codes
Each invariant (I1–I7) is a named Go function over the simulator's money ground
truth, the merchant's observed order state, and the event history. **Why:** a
merchant can 200-OK every request and still orphan an order or ship twice; only
cross-checking the two states finds it. This is the product's whole thesis.

### D-020 — I6 is tested by an attack, not by inspection
We cannot read a merchant's internals to see whether it verified a signature, so
I6 is checked behaviourally: the harness delivers a *forged* event (invalid
signature) for a probe order with no real payment, and flags the merchant if it
acted on it. **Why:** this is what an attacker would actually do, and it needs no
cooperation from the merchant beyond the adapter.

### D-021 — Bug zoo apps are one switch away from correct
Every zoo app is the same behaviour-configured merchant; a bug is a single
changed flag (skip a signature check, drop idempotency, ignore the webhook).
**Why:** that is how these bugs occur in real code, it keeps the "correct
control" genuinely comparable, and it makes a false positive on a control a
sharp signal. Five buggy apps (I1, I3, I5, and two I6) plus two correct controls
in v1; the remaining classic bugs (retry-after-timeout double capture, crash
between capture and fulfil) need the fault-driven HTTP harness and land with it.

## Fault injection & adapter (M3)

### D-015 — Faults live at the boundaries, decided from a dedicated RNG stream
Webhook faults (drop/duplicate/delay/reorder) are applied by a sink decorator at
the delivery boundary; API faults (5xx, commit-then-timeout, slow) are applied
server-side before/after an operation. All decisions draw from the engine's
`fault` sub-stream. **Why:** this is where these faults occur in production, and
keeping them out of the state machine lets the sim stay provably correct while
the merchant faces real chaos.

### D-016 — Stable decision IDs + aligned RNG consumption
Every fault decision point has a stable ID (`webhook#3`, `api#7`) and *always*
consumes the same random draws, even when disabled — a disabled point only
overrides its outcome to "none". **Why:** the shrinker (M5) disables individual
faults to minimize a failing trace; this guarantees disabling one fault never
shifts the randomness seen by any other, so shrinking converges instead of
chasing a moving target.

### D-017 — Commit-then-timeout = commit, deliver webhooks, return 504
The injected commit-then-timeout runs the operation (state changes, webhooks
fire) but returns HTTP 504. **Why:** this is the exact production hazard — the
server did the work, the client believes it failed — and it is the most common
cause of double charges when a merchant retries.

### D-018 — Merchant observed by four facts
The adapter reads `{order_id, status, fulfilled_count, refund_total}` over HTTP
or SQL. **Why:** these four are the minimum to check money/state consistency;
asking for more would raise the integration cost for every merchant tested.

## Razorpay / UPI semantics (M2)

### D-010 — Webhook signature = hex(HMAC_SHA256(webhook_secret, raw_body))
The `X-Razorpay-Signature` header is the hex HMAC-SHA256 of the **raw** request
body under the webhook secret; the merchant verifies by recomputing over the
bytes as received. DOUBLETAKE signs and transmits identical bytes. **Why:** this
is the scheme every Razorpay integration implements, and invariant I6 (reject
unsigned/invalid webhooks) is only meaningful if we sign exactly this way.
Source: Razorpay webhook docs (to be linked and re-verified in M6).

### D-011 — Payment (checkout) signature = hex(HMAC_SHA256(key_secret, order_id + "|" + payment_id))
The callback signature the merchant must verify server-side. Order matters:
`order_id` then `payment_id`, `|`-separated. The "client-callback trust" bug-zoo
app skips this check. Source: Razorpay checkout verification docs.

### D-012 — UPI payment lifecycle
Modelled states: `created → authorized → captured`, or `→ failed`; a fully
refunded captured payment reports `refunded`. **Deemed/pending** is modelled as
a prolonged `created` state that a scheduled event resolves. **Collect expiry:**
a `created` payment auto-fails after `AuthTimeout`. **Late-auth auto-refund:** an
`authorized` payment not captured within `CaptureWindow` is reversed (status
`failed`, reason auto-refunded) with no money reaching the merchant. **Why:**
these three timers are the real UPI hazards the checker must exercise. The exact
production window durations are configurable and **not yet verified** against
test mode (M6); defaults (5 min / 15 min) are placeholders.

### D-013 — One captured payment per order; second payment on a paid order rejected
An order settles with exactly one captured payment; `CreatePayment` on a `paid`
order is refused, and a second `Capture` on a payment returns "already captured"
(money moves once). **Why:** this matches Razorpay and makes the double-charge
hazard surface where it really does — a merchant creating a *new* order on a
commit-then-timeout retry — rather than from the sim moving money twice.

### D-014 — Sim permits refund while a dispute is open
The simulator does **not** block a refund on a payment with an open dispute, nor
a dispute loss after a refund, even though their sum can exceed the captured
amount. **Why:** both happen in production; preventing them in the sim would
hide exactly the money-loss (invariants I4/I5) the checker exists to catch. The
rule that a merchant must not refund during a dispute is the *merchant's*, and
the checker enforces it — not the backend.

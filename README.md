# DOUBLETAKE

A deterministic chaos simulator and invariant checker for payment integrations
(Razorpay / UPI). It runs your merchant app against a fake, fully deterministic
payment backend while injecting the nasty real-world conditions — dropped and
duplicated webhooks, commit-then-timeout API calls, double-taps, refund/dispute
races — and checks that your **order state** and **money state** stay consistent.

Think *Jepsen + Hypothesis for merchant payment code*. One seed drives everything;
the same seed replays a byte-identical history. CLI- and CI-first. No dashboards.

> **Status: M5 — shrinker (MVP core complete).** On a violation, DOUBLETAKE
> delta-debugs the scenario down to a minimal reproducer and emits a Go
> regression test plus a language-agnostic YAML scenario, so a fix stays fixed.
> That completes the M1–M5 MVP core: deterministic engine → Razorpay simulator →
> fault & behaviour injector → invariant checker + bug zoo → shrinker. Next are
> fidelity contract tests against real Razorpay test mode (M6) and the
> `doubletake fix` agent (M7). See the roadmap below.

## Try the core

```sh
make selftest
# or:
go run ./cmd/doubletake selftest -runs 100 -timeline
```

This replays a chaotic demo scenario 100 times and confirms every run produces an
identical history hash. `exit 0` and a matching hash = determinism holds.

## Try the checker & shrinker

```sh
go run ./cmd/doubletake check                     # run the bug zoo through I1–I7
go run ./cmd/doubletake bench -seeds 100          # write bench/REPORT.md
go run ./cmd/doubletake shrink -app callback-only # minimal reproducer + timeline
go run ./cmd/doubletake sim                        # run the Razorpay-compatible backend
go test ./internal/httpzoo/                        # drive real Python & Node apps over HTTP
```

## How it works (M1)

- **Virtual clock** — logical time, advanced only by the scheduler; never the wall clock.
- **Scheduler** — a discrete-event min-heap with a total `(time, seq)` order, so same-instant events fire FIFO and dispatch is race-free.
- **Seeded RNG** — independent named sub-streams, so adding a fault type later doesn't shift an existing seed's behaviour.
- **History** — an append-only ground-truth log with a canonical SHA-256 identity.

Design assumptions are recorded in [DECISIONS.md](DECISIONS.md).

## Roadmap

| Milestone | Contents |
|-----------|----------|
| **M1 ✅** | Deterministic core: clock, scheduler, seeded RNG, history, determinism test |
| **M2 ✅** | Razorpay-compatible simulator: Orders/Payments/Refunds/Disputes, UPI state machine, HMAC signing, HTTP server |
| **M3 ✅** | Fault injector (webhook drop/dup/delay/reorder, API 5xx/slow/commit-then-timeout), 5 customer programs, merchant adapter (HTTP/SQL), process controller |
| **M4 ✅** | Checker (invariants I1–I7) + 7-app bug zoo (5 buggy + 2 correct controls); `doubletake check` / `bench` + detection report |
| **M5 ✅** | Shrinker: delta-debug (ddmin) to a minimal 1-step failing trace; emits a Go regression test + language-agnostic YAML scenario |
| **+** | Cross-process HTTP harness: zero-dependency **Python** and **Node** merchant apps driven over real HTTP against the sim; proves I1/I3/I6 are caught the same in any language |
| M6 | Fidelity contract tests vs real Razorpay test mode; `FIDELITY.md` |
| M7 | `doubletake fix` agent loop with harness verification |
| M8 | Real-world runs, `REPORT.md`, release v0.1 with GitHub Action |

## Non-goals

No web dashboard. No production monitoring. No live-mode keys, ever. v1 covers
UPI + Orders/Payments/Refunds/Webhooks only (not cards/netbanking).

## License

TBD (will be an OSI-approved open-source license at v0.1).

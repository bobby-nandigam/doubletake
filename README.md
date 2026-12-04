# DOUBLETAKE

**A crash-test dummy for online-payment code.** It safely rehearses thousands of
things that go wrong during real payments — a confirmation that never arrives, one
that arrives twice, a charge that times out halfway — and tells you, in plain terms,
whenever your shop would **lose money, give away goods, or charge a customer twice.**

No real money. No real cards. It never touches your live payment account.

### ▶ Try it live — [doubletake-mocha.vercel.app](https://doubletake-mocha.vercel.app)

Pick a shop's payment code, hit **Run chaos test**, and watch the real checker (the
actual Go engine, compiled to WebAssembly) decide whether money and orders stayed in
agreement — right in your browser, no install.

## In plain English

Imagine a customer pays on your website. Behind the scenes, your code and the payment
company (Razorpay) exchange a flurry of messages. On a bad day, some of those messages
get **lost, duplicated, delayed, or cut off mid-way** — and that's exactly when payment
code quietly breaks and money goes missing.

DOUBLETAKE stands in for the payment company and deliberately causes that bad day, over
and over, while watching whether your order records and the actual money ever fall out
of sync.

![How DOUBLETAKE works](docs/images/how-it-works.svg)

### Why it matters

![The bugs that cost money](docs/images/the-problem.svg)

A normal test checks "did the website reply "OK?"" — but a payment can reply "OK" and
**still** leave a customer charged with nothing to show for it, or ship an order twice.
DOUBLETAKE checks the thing that actually matters: **did the money and the order stay in
agreement?**

### What it promises to catch

- **Paid but not delivered** — money taken, order never fulfilled.
- **Delivered for free** — order fulfilled with no real payment behind it.
- **Done twice** — the same order shipped, or the same refund paid, more than once.
- **Paid out more than taken in** — refunds plus lost disputes exceeding the charge.
- **Refund during an open dispute** — paying twice for one complaint.
- **Trusting a forged message** — acting on a fake "payment done" notification.
- **Drifting out of sync** — your records disagreeing with the real payment state.

When it finds a problem, it **shrinks it to the simplest possible example** and writes a
ready-made test, so once you fix it, it can never silently come back.

---

> _The rest of this page is for developers._

Technically: a deterministic chaos simulator and invariant checker for payment
integrations (Razorpay / UPI) — *Jepsen + Hypothesis for merchant payment code*. It runs
your merchant app against a fake, fully deterministic payment backend while injecting
dropped/duplicated/reordered webhooks, commit-then-timeout API calls, double-taps and
refund/dispute races, and checks that your **order state** and **money state** stay
consistent. One seed drives everything; the same seed replays a byte-identical history.
CLI- and CI-first. No dashboards.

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
| **M1 ✓** | Deterministic core: clock, scheduler, seeded RNG, history, determinism test |
| **M2 ✓** | Razorpay-compatible simulator: Orders/Payments/Refunds/Disputes, UPI state machine, HMAC signing, HTTP server |
| **M3 ✓** | Fault injector (webhook drop/dup/delay/reorder, API 5xx/slow/commit-then-timeout), 5 customer programs, merchant adapter (HTTP/SQL), process controller |
| **M4 ✓** | Checker (invariants I1–I7) + 7-app bug zoo (5 buggy + 2 correct controls); `doubletake check` / `bench` + detection report |
| **M5 ✓** | Shrinker: delta-debug (ddmin) to a minimal 1-step failing trace; emits a Go regression test + language-agnostic YAML scenario |
| **+** | Cross-process HTTP harness: zero-dependency **Python** and **Node** merchant apps driven over real HTTP against the sim; proves I1/I3/I6 are caught the same in any language |
| M6 | Fidelity contract tests vs real Razorpay test mode; `FIDELITY.md` |
| M7 | `doubletake fix` agent loop with harness verification |
| M8 | Real-world runs, `REPORT.md`, release v0.1 with GitHub Action |

## Non-goals

No web dashboard. No production monitoring. No live-mode keys, ever. v1 covers
UPI + Orders/Payments/Refunds/Webhooks only (not cards/netbanking).

## License

TBD (will be an OSI-approved open-source license at v0.1).

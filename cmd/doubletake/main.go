// Command doubletake is the single-binary CLI for the DOUBLETAKE payment chaos
// simulator and invariant checker.
//
// At milestone M1 only the deterministic core exists, so the CLI exposes just
// enough to see it working:
//
//	doubletake version              print the build version
//	doubletake selftest [flags]     run the demo scenario and prove determinism
//
// Later milestones add `sim`, `check`, `init` and `fix` subcommands.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/bench"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/shrink"
	"github.com/bobby-nandigam/doubletake/internal/sim"
	"github.com/bobby-nandigam/doubletake/internal/zoo"
)

const version = "0.0.1-m1"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "-v", "--version":
		fmt.Printf("doubletake %s\n", version)
	case "selftest":
		os.Exit(selftest(os.Args[2:]))
	case "sim":
		os.Exit(runSim(os.Args[2:]))
	case "check":
		os.Exit(runCheck(os.Args[2:]))
	case "bench":
		os.Exit(runBench(os.Args[2:]))
	case "shrink":
		os.Exit(runShrink(os.Args[2:]))
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "doubletake: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `doubletake — deterministic chaos simulator for payment integrations

usage:
  doubletake version
  doubletake selftest [flags]      prove the deterministic core
  doubletake sim [flags]           run the Razorpay-compatible simulator
  doubletake check [flags]         run the bug zoo through the checker
  doubletake bench [flags]         run the full zoo and write a detection report
  doubletake shrink [flags]        minimize a failing app to a regression test

run "doubletake <command> -h" for a command's flags.
`)
}

// selftest runs the demo scenario repeatedly and verifies every run produces an
// identical history hash — the M1 determinism guarantee, visible from the CLI.
func selftest(args []string) int {
	fs := flag.NewFlagSet("selftest", flag.ExitOnError)
	seed := fs.Uint64("seed", 0xD00B1E, "simulation seed")
	runs := fs.Int("runs", 100, "number of replays to compare")
	showTimeline := fs.Bool("timeline", false, "print the run's event timeline")
	fs.Parse(args)

	if *runs < 1 {
		*runs = 1
	}

	first := core.RunDemo(*seed)
	want := first.History().Hash()

	for i := 1; i < *runs; i++ {
		got := core.RunDemo(*seed).History().Hash()
		if got != want {
			fmt.Printf("NON-DETERMINISTIC: run %d diverged\n  seed:  %d\n  want:  %s\n  got:   %s\n",
				i, *seed, want, got)
			return 1
		}
	}

	if *showTimeline {
		fmt.Print(first.History().Dump())
		fmt.Println()
	}

	fmt.Printf("deterministic: %d/%d runs identical\n", *runs, *runs)
	fmt.Printf("  seed:    %d\n", *seed)
	fmt.Printf("  events:  %d records\n", first.History().Len())
	fmt.Printf("  hash:    %s\n", want)
	return 0
}

// runSim starts the Razorpay-compatible HTTP simulator and serves until killed.
// Point an unmodified merchant integration's Razorpay base URL at it.
func runSim(args []string) int {
	fs := flag.NewFlagSet("sim", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "listen address")
	seed := fs.Uint64("seed", 1, "simulation seed (determinism)")
	webhookURL := fs.String("webhook-url", "", "merchant webhook endpoint (empty = record only)")
	authTimeout := fs.Duration("auth-timeout", 5*time.Minute, "UPI collect expiry window")
	captureWindow := fs.Duration("capture-window", 15*time.Minute, "auto-refund window for uncaptured authorizations")
	fs.Parse(args)

	eng := core.New(*seed)
	cfg := sim.DefaultConfig()
	cfg.AuthTimeout = *authTimeout
	cfg.CaptureWindow = *captureWindow
	srv := sim.NewServer(eng, cfg, *webhookURL)

	fmt.Printf("doubletake sim on http://%s  (seed=%d)\n", *addr, *seed)
	fmt.Printf("  key id:        %s\n", cfg.KeyID)
	fmt.Printf("  key secret:    %s\n", cfg.KeySecret)
	fmt.Printf("  webhook secret:%s\n", cfg.WebhookSecret)
	fmt.Printf("  webhook url:   %q\n", *webhookURL)
	fmt.Println("  NOTE: virtual time advances only via POST /_sim/advance {\"ms\":N}")

	if err := http.ListenAndServe(*addr, srv); err != nil {
		fmt.Fprintf(os.Stderr, "doubletake sim: %v\n", err)
		return 1
	}
	return 0
}

// runCheck runs each zoo app once and prints the checker's verdict.
func runCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	seed := fs.Uint64("seed", 1, "seed to run each app at")
	fs.Parse(args)

	fmt.Printf("doubletake check — zoo at seed %d\n\n", *seed)
	bad := 0
	for _, spec := range zoo.Catalog() {
		d := zoo.RunApp(*seed, spec)
		kind := "correct"
		if spec.Expect != "" {
			kind = "buggy(" + spec.Expect + ")"
		}
		ok := (spec.Expect == "" && !d.Detected) || (spec.Expect != "" && d.ExpectHit)
		mark := "ok"
		if !ok {
			mark = "WRONG"
			bad++
		}
		fmt.Printf("  %-22s %-14s %d violation(s)  [%s]\n", spec.Name, kind, len(d.Violations), mark)
		for _, v := range d.Violations {
			fmt.Printf("       - %s %s: %s (%s)\n", v.Invariant, v.Name, v.Detail, short(v.OrderID))
		}
	}
	if bad != 0 {
		fmt.Printf("\n%d app(s) did not match expectation\n", bad)
		return 1
	}
	fmt.Printf("\nall apps matched expectation\n")
	return 0
}

// runBench runs the whole zoo over many seeds and writes the detection report.
func runBench(args []string) int {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	seeds := fs.Int("seeds", 100, "seeds per app")
	out := fs.String("out", "bench/REPORT.md", "report output path")
	fs.Parse(args)

	rep := bench.Run(*seeds)
	md := rep.Markdown()
	if err := os.MkdirAll(dirOf(*out), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "doubletake bench: %v\n", err)
		return 1
	}
	if err := os.WriteFile(*out, []byte(md), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "doubletake bench: %v\n", err)
		return 1
	}
	fmt.Printf("wrote %s (seeds=%d, %s)\n", *out, *seeds, rep.Elapsed.Round(time.Millisecond))
	if rep.Pass() {
		fmt.Println("bench PASS: all bugs caught, no false positives")
		return 0
	}
	fmt.Println("bench FAIL")
	return 1
}

// runShrink minimizes a failing app to a minimal reproducer and optionally
// writes the regression artifacts.
func runShrink(args []string) int {
	fs := flag.NewFlagSet("shrink", flag.ExitOnError)
	app := fs.String("app", "", "zoo app name to shrink (default: all buggy apps)")
	seed := fs.Uint64("seed", 1, "seed to reproduce at")
	emitDir := fs.String("emit", "", "directory to write <app>.regression.yaml and _test.go into")
	fs.Parse(args)

	var specs []zoo.Spec
	for _, s := range zoo.Catalog() {
		if *app != "" {
			if s.Name == *app {
				specs = append(specs, s)
			}
			continue
		}
		if s.Expect != "" {
			specs = append(specs, s)
		}
	}
	if len(specs) == 0 {
		fmt.Fprintf(os.Stderr, "doubletake shrink: no matching app %q\n", *app)
		return 2
	}

	rc := 0
	for _, spec := range specs {
		m, ok := shrink.Shrink(*seed, spec)
		if !ok {
			fmt.Printf("%s: no failure at seed %d (nothing to shrink)\n\n", spec.Name, *seed)
			continue
		}
		fmt.Printf("== %s ==\n", spec.Name)
		fmt.Printf("  bug:        %s\n", spec.Bug)
		fmt.Printf("  invariant:  %s — %s\n", m.Invariant, m.Violation.Name)
		fmt.Printf("  seed:       %d\n", m.Seed)
		fmt.Printf("  minimal:    %d of %d steps  %v\n", len(m.Steps), m.FullSteps, m.Steps)
		fmt.Printf("  timeline:\n")
		for _, line := range splitLines(m.Timeline) {
			fmt.Printf("    %s\n", line)
		}
		if *emitDir != "" {
			if err := os.MkdirAll(*emitDir, 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "  emit: %v\n", err)
				rc = 1
			} else {
				yamlPath := *emitDir + "/" + spec.Name + ".regression.yaml"
				goPath := *emitDir + "/" + strings.NewReplacer("-", "_").Replace(spec.Name) + "_regression_test.go"
				os.WriteFile(yamlPath, []byte(m.EmitYAML()), 0o644)
				os.WriteFile(goPath, []byte(m.EmitGoTest()), 0o644)
				fmt.Printf("  wrote:      %s\n              %s\n", yamlPath, goPath)
			}
		}
		fmt.Println()
	}
	return rc
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

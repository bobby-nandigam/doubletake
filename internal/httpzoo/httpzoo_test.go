package httpzoo

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bobby-nandigam/doubletake/internal/check"
)

// runtimes maps a language to the command that runs its merchant app, skipping
// the language if the interpreter is not installed.
func runtimes(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	if p, err := exec.LookPath("python3"); err == nil {
		out["python"] = []string{p, mustAbs(t, "../../apps/python/merchant.py")}
	}
	if p, err := exec.LookPath("node"); err == nil {
		out["node"] = []string{p, mustAbs(t, "../../apps/node/merchant.js")}
	}
	return out
}

func mustAbs(t *testing.T, rel string) string {
	t.Helper()
	p, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func has(vs []check.Violation, inv string) bool {
	for _, v := range vs {
		if v.Invariant == inv {
			return true
		}
	}
	return false
}

// TestCrossLanguageDetection runs the correct config and each buggy config in
// every available language, asserting the correct app is clean and each bug is
// caught on its invariant — the same verdicts as the in-process Go zoo.
func TestCrossLanguageDetection(t *testing.T) {
	rts := runtimes(t)
	if len(rts) == 0 {
		t.Skip("neither python3 nor node available")
	}

	cases := []struct {
		name   string
		env    map[string]string
		forge  bool
		expect string // "" = expect clean
	}{
		{name: "correct", env: nil, expect: ""},
		{name: "non-idempotent", env: map[string]string{"IDEMPOTENT": "0"}, expect: "I3"},
		{name: "callback-only", env: map[string]string{"FULFIL_ON_WEBHOOK": "0"}, expect: "I1"},
		{name: "no-webhook-sig", env: map[string]string{"VERIFY_WEBHOOK": "0"}, forge: true, expect: "I6"},
	}

	for lang, argv := range rts {
		for _, c := range cases {
			t.Run(lang+"/"+c.name, func(t *testing.T) {
				res, err := Run(Config{Seed: 1, MerchantArgs: argv, Env: c.env, ForgeryProbe: c.forge})
				if err != nil {
					t.Fatalf("run failed: %v\nmerchant stderr:\n%s", err, res.Stderr)
				}
				if c.expect == "" {
					if len(res.Violations) != 0 {
						t.Fatalf("correct %s app flagged: %+v", lang, res.Violations)
					}
					return
				}
				if !has(res.Violations, c.expect) {
					t.Fatalf("%s/%s: expected %s, got %+v\nstderr:\n%s",
						lang, c.name, c.expect, res.Violations, res.Stderr)
				}
			})
		}
	}
}

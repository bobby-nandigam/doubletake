package shrink

import (
	"strings"
	"testing"

	"github.com/bobby-nandigam/doubletake/internal/check"
	"github.com/bobby-nandigam/doubletake/internal/zoo"
)

func buggySpecs() []zoo.Spec {
	var out []zoo.Spec
	for _, s := range zoo.Catalog() {
		if s.Expect != "" {
			out = append(out, s)
		}
	}
	return out
}

// Every buggy app must shrink, still trip its invariant, and reach a 1-minimal
// step set (removing any single remaining step stops the failure).
func TestShrinkMinimal(t *testing.T) {
	for _, spec := range buggySpecs() {
		t.Run(spec.Name, func(t *testing.T) {
			m, ok := Shrink(1, spec)
			if !ok {
				t.Fatalf("%s did not fail, nothing to shrink", spec.Name)
			}
			if m.Invariant != spec.Expect {
				t.Fatalf("%s shrank on %s, expected %s", spec.Name, m.Invariant, spec.Expect)
			}
			if len(m.Steps) == 0 {
				t.Fatalf("%s shrank to zero steps", spec.Name)
			}
			// Minimal set still fails.
			if !hasInv(check.Check(zoo.RunSteps(1, spec, m.Steps)), m.Invariant) {
				t.Fatalf("%s: minimal set does not reproduce", spec.Name)
			}
			// 1-minimality: removing any one step stops reproduction.
			for i := range m.Steps {
				reduced := append(append([]string{}, m.Steps[:i]...), m.Steps[i+1:]...)
				if hasInv(check.Check(zoo.RunSteps(1, spec, reduced)), m.Invariant) {
					t.Fatalf("%s: not 1-minimal, %q still fails without %q", spec.Name, reduced, m.Steps[i])
				}
			}
		})
	}
}

// The correct controls have nothing to shrink.
func TestShrinkCorrectNoFailure(t *testing.T) {
	for _, spec := range zoo.Catalog() {
		if spec.Expect != "" {
			continue
		}
		if _, ok := Shrink(1, spec); ok {
			t.Fatalf("correct app %s reported a failure to shrink", spec.Name)
		}
	}
}

// The emitted regression artifacts must reference the seed, invariant and steps.
func TestEmit(t *testing.T) {
	spec := buggySpecs()[0]
	m, ok := Shrink(1, spec)
	if !ok {
		t.Fatal("expected a failure")
	}
	yaml := m.EmitYAML()
	for _, want := range []string{"seed:", "expect_invariant: " + m.Invariant, "steps:", m.Steps[0]} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("YAML missing %q:\n%s", want, yaml)
		}
	}
	gotest := m.EmitGoTest()
	for _, want := range []string{"package regression", "func TestRegression_", m.Invariant, "zoo.RunSteps(", "check.Check("} {
		if !strings.Contains(gotest, want) {
			t.Fatalf("Go test missing %q:\n%s", want, gotest)
		}
	}
}

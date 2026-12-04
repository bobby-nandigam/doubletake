//go:build js && wasm

// Command wasm exposes the real DOUBLETAKE checker and shrinker to the browser
// via WebAssembly, so the live demo runs the actual Go engine client-side — no
// backend, no mocked results. The same packages that power the CLI are compiled
// here to js/wasm and called from JavaScript.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/bobby-nandigam/doubletake/internal/check"
	"github.com/bobby-nandigam/doubletake/internal/shrink"
	"github.com/bobby-nandigam/doubletake/internal/zoo"
)

func main() {
	js.Global().Set("dtCatalog", js.FuncOf(catalog))
	js.Global().Set("dtRun", js.FuncOf(runApp))
	js.Global().Set("dtShrink", js.FuncOf(shrinkApp))
	js.Global().Set("dtReady", js.ValueOf(true))
	select {} // keep the Go runtime alive for callbacks
}

func toJSON(v any) any {
	b, _ := json.Marshal(v)
	return string(b)
}

func findSpec(name string) (zoo.Spec, bool) {
	for _, s := range zoo.Catalog() {
		if s.Name == name {
			return s, true
		}
	}
	return zoo.Spec{}, false
}

type appInfo struct {
	Name    string `json:"name"`
	Bug     string `json:"bug"`
	Expect  string `json:"expect"`
	Correct bool   `json:"correct"`
}

func catalog(this js.Value, args []js.Value) any {
	var out []appInfo
	for _, s := range zoo.Catalog() {
		out = append(out, appInfo{s.Name, s.Bug, s.Expect, s.Expect == ""})
	}
	return toJSON(out)
}

type orderOut struct {
	Scenario  string `json:"scenario"`
	OrderID   string `json:"order_id"`
	Status    string `json:"status"`
	Fulfilled int    `json:"fulfilled"`
	Refund    int64  `json:"refund"`
	Captured  int64  `json:"captured"`
	Forgery   bool   `json:"forgery"`
}

type violationOut struct {
	Invariant string `json:"invariant"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	OrderID   string `json:"order_id"`
}

type runOut struct {
	App        string         `json:"app"`
	Bug        string         `json:"bug"`
	Correct    bool           `json:"correct"`
	Expect     string         `json:"expect"`
	Pass       bool           `json:"pass"`
	Seed       uint64         `json:"seed"`
	Orders     []orderOut     `json:"orders"`
	Violations []violationOut `json:"violations"`
}

func runApp(this js.Value, args []js.Value) any {
	name := args[0].String()
	seed := uint64(args[1].Int())
	spec, ok := findSpec(name)
	if !ok {
		return toJSON(map[string]string{"error": "unknown app"})
	}

	r := zoo.RunScenario(seed, spec)
	vs := check.Check(r)

	capByOrder := map[string]int64{}
	for _, pid := range r.Sim.PaymentIDs() {
		if p, ok := r.Sim.Payment(pid); ok {
			capByOrder[p.OrderID] += r.Sim.CapturedAmount(pid)
		}
	}

	steps := zoo.AllSteps()
	var orders []orderOut
	for i, ov := range r.Orders {
		scenario := ""
		if i < len(steps) {
			scenario = zoo.StepLabel(steps[i])
		}
		orders = append(orders, orderOut{
			Scenario:  scenario,
			OrderID:   ov.OrderID,
			Status:    ov.Obs.Status,
			Fulfilled: ov.Obs.FulfilledCount,
			Refund:    ov.Obs.RefundTotal,
			Captured:  capByOrder[ov.OrderID],
			Forgery:   ov.ForgeryTarget,
		})
	}

	var vout []violationOut
	for _, v := range vs {
		vout = append(vout, violationOut{v.Invariant, v.Name, v.Detail, v.OrderID})
	}

	return toJSON(runOut{
		App: spec.Name, Bug: spec.Bug, Correct: spec.Expect == "", Expect: spec.Expect,
		Pass: len(vs) == 0, Seed: seed, Orders: orders, Violations: vout,
	})
}

type shrinkOut struct {
	Failed        bool     `json:"failed"`
	Invariant     string   `json:"invariant"`
	ViolationName string   `json:"violation_name"`
	Steps         []string `json:"steps"`
	FullSteps     int      `json:"full_steps"`
	Timeline      string   `json:"timeline"`
	GoTest        string   `json:"go_test"`
	YAML          string   `json:"yaml"`
}

func shrinkApp(this js.Value, args []js.Value) any {
	name := args[0].String()
	seed := uint64(args[1].Int())
	spec, ok := findSpec(name)
	if !ok {
		return toJSON(map[string]string{"error": "unknown app"})
	}
	m, failed := shrink.Shrink(seed, spec)
	if !failed {
		return toJSON(shrinkOut{Failed: false})
	}
	labels := make([]string, len(m.Steps))
	for i, s := range m.Steps {
		labels[i] = zoo.StepLabel(s)
	}
	return toJSON(shrinkOut{
		Failed: true, Invariant: m.Invariant, ViolationName: m.Violation.Name,
		Steps: labels, FullSteps: m.FullSteps, Timeline: m.Timeline,
		GoTest: m.EmitGoTest(), YAML: m.EmitYAML(),
	})
}

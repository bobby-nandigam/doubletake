package fault

import (
	"strings"
	"testing"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// planKinds runs n webhook + n api decisions and returns the recorded kinds.
func planKinds(seed uint64, disable ...string) []string {
	eng := core.New(seed)
	inj := NewInjector(eng, Chaos())
	inj.Disable(disable...)
	for i := 0; i < 20; i++ {
		inj.Webhook()
		inj.API()
	}
	out := make([]string, len(inj.Plan().Decisions))
	for i, d := range inj.Plan().Decisions {
		out[i] = d.ID + ":" + d.Kind
	}
	return out
}

func TestInjectorDeterministic(t *testing.T) {
	a := planKinds(99)
	b := planKinds(99)
	if len(a) != len(b) {
		t.Fatalf("length mismatch %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("decision %d differs: %q vs %q", i, a[i], b[i])
		}
	}
}

// TestDisableDoesNotShiftOthers is the property the shrinker relies on: turning
// off one decision point changes only that point's outcome, never any other's.
func TestDisableDoesNotShiftOthers(t *testing.T) {
	base := planKinds(7)
	disabled := planKinds(7, "webhook#3")

	if len(base) != len(disabled) {
		t.Fatalf("length changed after disable")
	}
	for i := range base {
		if strings.HasPrefix(base[i], "webhook#3:") {
			if disabled[i] != "webhook#3:none" {
				t.Fatalf("disabled target = %q, want webhook#3:none", disabled[i])
			}
			continue
		}
		if base[i] != disabled[i] {
			t.Fatalf("decision %d shifted by disabling another point: %q -> %q", i, base[i], disabled[i])
		}
	}
}

func fakeEvent(name string) sim.WebhookEvent {
	return sim.WebhookEvent{Name: name, Raw: []byte(`{}`), Signature: "sig"}
}

func TestWebhookDrop(t *testing.T) {
	eng := core.New(1)
	inj := NewInjector(eng, Policy{WebhookDrop: 1.0})
	term := &sim.RecordingSink{}
	fs := NewWebhookFaultSink(eng, inj, term)
	for i := 0; i < 5; i++ {
		fs.Deliver(fakeEvent("payment.captured"))
	}
	if len(term.Events) != 0 {
		t.Fatalf("drop-all policy delivered %d events", len(term.Events))
	}
}

func TestWebhookDuplicate(t *testing.T) {
	eng := core.New(1)
	inj := NewInjector(eng, Policy{WebhookDuplicate: 1.0})
	term := &sim.RecordingSink{}
	fs := NewWebhookFaultSink(eng, inj, term)
	fs.Deliver(fakeEvent("payment.captured"))
	if len(term.Events) != 2 {
		t.Fatalf("duplicate policy delivered %d events, want 2", len(term.Events))
	}
}

func TestWebhookDelay(t *testing.T) {
	eng := core.New(1)
	inj := NewInjector(eng, Policy{WebhookDelay: 1.0, WebhookDelayMax: time.Minute})
	term := &sim.RecordingSink{}
	fs := NewWebhookFaultSink(eng, inj, term)

	fs.Deliver(fakeEvent("payment.captured"))
	if len(term.Events) != 0 {
		t.Fatalf("delayed event delivered immediately (%d)", len(term.Events))
	}
	eng.Advance(eng.Now().Add(2 * time.Minute))
	if len(term.Events) != 1 {
		t.Fatalf("delayed event not delivered after advance (%d)", len(term.Events))
	}
}

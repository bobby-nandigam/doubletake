package fault

import (
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// WebhookFaultSink sits between the simulator and the terminal sink (which
// records and, in server mode, POSTs to the merchant). It applies drop,
// duplicate and delay decisions from the injector. Reordering is an emergent
// consequence of delay: a delayed event is re-scheduled on the engine and so
// can land after events emitted later, exactly as a slow network would do.
//
// Delayed deliveries fire when virtual time is advanced, appending to the
// terminal sink inside that advance operation — the server then flushes them to
// the merchant outside its lock, preserving the no-deadlock property (D-008).
type WebhookFaultSink struct {
	eng      *core.Engine
	inj      *Injector
	terminal sim.WebhookSink
}

// NewWebhookFaultSink wraps terminal with fault injection.
func NewWebhookFaultSink(eng *core.Engine, inj *Injector, terminal sim.WebhookSink) *WebhookFaultSink {
	return &WebhookFaultSink{eng: eng, inj: inj, terminal: terminal}
}

// Deliver applies the injector's decision for this webhook.
func (s *WebhookFaultSink) Deliver(ev sim.WebhookEvent) {
	out := s.inj.Webhook()
	switch {
	case out.Drop:
		// Swallowed; the injector has already recorded the drop.
		return
	case out.Duplicate:
		s.terminal.Deliver(ev)
		s.terminal.Deliver(ev)
	case out.Delay > 0:
		e := ev // capture by value
		s.eng.ScheduleAfter(out.Delay, "webhook.delayed", func(*core.Engine) {
			s.terminal.Deliver(e)
		})
	default:
		s.terminal.Deliver(ev)
	}
}

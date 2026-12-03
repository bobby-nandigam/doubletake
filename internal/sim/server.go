package sim

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// Server exposes a Simulator over HTTP so an unmodified merchant integration can
// point its Razorpay base URL at it. Two route families are served:
//
//   - /v1/...   the Razorpay-compatible REST surface the merchant calls
//     (orders, payment fetch, capture, refund), HTTP Basic auth.
//   - /_sim/... harness/customer control the merchant never sees: initiate a
//     UPI payment, authorize/fail it, raise/resolve disputes, and
//     advance virtual time. These stand in for actions that happen in
//     the customer's UPI app and on the bank/network side.
//
// Determinism is preserved despite real sockets and many handler goroutines:
// every operation runs under one mutex (the Simulator and engine are
// single-threaded by contract), virtual time moves only via /_sim/advance, and
// webhooks emitted during an operation are buffered and POSTed to the merchant
// *after* the lock is released, so a merchant that calls back in cannot
// deadlock. See DECISIONS.md D-008.
type Server struct {
	mu   sync.Mutex
	eng  *core.Engine
	sim  *Simulator
	sink *RecordingSink // records every emitted webhook, in order

	webhookURL string       // merchant endpoint; empty = record only, don't POST
	client     *http.Client // delivers webhooks out-of-band
	delivered  int          // index into sink.Events of the next undelivered event

	apiFault func() APIFault // optional per-call API fault decision

	mux *http.ServeMux
}

// APIFault describes how to perturb a single mutating API call. It is populated
// by the fault injector (which lives in a higher-level package to avoid an
// import cycle) and handed to the server via SetAPIFaultHook.
type APIFault struct {
	Error         bool // return 5xx without committing
	CommitTimeout bool // commit, then make the client see a 504 timeout
}

// NewServer builds a Server. webhookURL is the merchant's webhook endpoint
// (may be empty for REST-only tests). The Simulator is created internally so
// its sink is the one the Server drains.
func NewServer(eng *core.Engine, cfg Config, webhookURL string) *Server {
	return NewServerWithWebhookWrap(eng, cfg, webhookURL, nil)
}

// NewServerWithWebhookWrap is like NewServer but inserts a caller-provided sink
// between the simulator and the terminal recording buffer. wrap receives the
// terminal sink (which records every event for draining to the merchant) and
// returns the sink the simulator should deliver to — typically a fault sink.
// A nil wrap means no middleware.
func NewServerWithWebhookWrap(eng *core.Engine, cfg Config, webhookURL string, wrap func(terminal WebhookSink) WebhookSink) *Server {
	rec := &RecordingSink{}
	var simSink WebhookSink = rec
	if wrap != nil {
		simSink = wrap(rec)
	}
	s := &Server{
		eng:        eng,
		sim:        New(eng, cfg, simSink),
		sink:       rec,
		webhookURL: webhookURL,
		client:     &http.Client{Timeout: 5 * time.Second},
	}
	s.routes()
	return s
}

// SetAPIFaultHook installs a function consulted before each mutating Razorpay
// API call (capture, refund). It returns the fault to apply, or the zero
// APIFault for none. The hook runs under the server lock.
func (s *Server) SetAPIFaultHook(h func() APIFault) { s.apiFault = h }

// Sim returns the underlying Simulator (ground truth for the checker).
func (s *Server) Sim() *Simulator { return s.sim }

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) routes() {
	m := http.NewServeMux()
	// Razorpay-compatible surface (merchant-facing, authenticated).
	m.HandleFunc("POST /v1/orders", s.auth(s.createOrder))
	m.HandleFunc("GET /v1/orders/{id}", s.auth(s.getOrder))
	m.HandleFunc("GET /v1/payments/{id}", s.auth(s.getPayment))
	m.HandleFunc("POST /v1/payments/{id}/capture", s.auth(s.capture))
	m.HandleFunc("POST /v1/payments/{id}/refund", s.auth(s.refund))
	m.HandleFunc("POST /v1/payments/{id}/refunds", s.auth(s.refund)) // alias Razorpay also serves
	m.HandleFunc("GET /v1/refunds/{id}", s.auth(s.getRefund))

	// Harness/customer control surface (never seen by the merchant).
	m.HandleFunc("POST /_sim/payments", s.createPayment)
	m.HandleFunc("POST /_sim/payments/{id}/authorize", s.authorize)
	m.HandleFunc("POST /_sim/payments/{id}/fail", s.fail)
	m.HandleFunc("POST /_sim/payments/{id}/dispute", s.dispute)
	m.HandleFunc("POST /_sim/disputes/{id}/resolve", s.resolveDispute)
	m.HandleFunc("POST /_sim/advance", s.advance)
	m.HandleFunc("GET /_sim/time", s.getTime)
	m.HandleFunc("GET /_sim/webhooks", s.listWebhooks)
	s.mux = m
}

// auth wraps a handler with Razorpay-style HTTP Basic authentication.
func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.sim.Config()
		user, pass, ok := r.BasicAuth()
		idOK := subtle.ConstantTimeCompare([]byte(user), []byte(cfg.KeyID)) == 1
		secOK := subtle.ConstantTimeCompare([]byte(pass), []byte(cfg.KeySecret)) == 1
		if !ok || !idOK || !secOK {
			writeErr(w, http.StatusUnauthorized, &APIError{Code: errBadRequest, Description: "Authentication failed"})
			return
		}
		h(w, r)
	}
}

// do runs op under the lock, then delivers any webhooks emitted during it to the
// merchant outside the lock. op returns the HTTP status and body to write.
func (s *Server) do(w http.ResponseWriter, op func() (int, any)) {
	s.mu.Lock()
	status, body := op()
	pending := append([]WebhookEvent(nil), s.sink.Events[s.delivered:]...)
	s.delivered = len(s.sink.Events)
	s.mu.Unlock()

	s.deliver(pending)
	writeJSON(w, status, body)
}

// doMutating runs a mutating Razorpay op under the lock while applying any
// injected API fault. On an injected error it skips the op and returns 5xx. On
// commit-then-timeout it runs the op (committing the state change and delivering
// its webhooks) but returns a 504, so the merchant sees a timeout for work that
// actually succeeded — the fault that most often causes double charges.
func (s *Server) doMutating(w http.ResponseWriter, op func() (int, any)) {
	s.mu.Lock()
	var f APIFault
	if s.apiFault != nil {
		f = s.apiFault()
	}
	if f.Error {
		s.mu.Unlock()
		writeErr(w, http.StatusInternalServerError, &APIError{Code: errServerError, Description: "the server encountered an error (injected)"})
		return
	}
	status, body := op()
	pending := append([]WebhookEvent(nil), s.sink.Events[s.delivered:]...)
	s.delivered = len(s.sink.Events)
	s.mu.Unlock()

	s.deliver(pending)
	if f.CommitTimeout {
		writeErr(w, http.StatusGatewayTimeout, &APIError{Code: errGatewayError, Description: "gateway timeout (injected; the operation may have completed)"})
		return
	}
	writeJSON(w, status, body)
}

// deliver POSTs buffered webhooks to the merchant endpoint, if one is set.
func (s *Server) deliver(evs []WebhookEvent) {
	if s.webhookURL == "" {
		return
	}
	for _, ev := range evs {
		req, err := http.NewRequest(http.MethodPost, s.webhookURL, bytes.NewReader(ev.Raw))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Razorpay-Signature", ev.Signature)
		req.Header.Set("X-Razorpay-Event-Id", ev.Name)
		if resp, err := s.client.Do(req); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
}

// ---- Razorpay-compatible handlers --------------------------------------

type createOrderReq struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Receipt  string `json:"receipt"`
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) {
	var req createOrderReq
	if !decode(w, r, &req) {
		return
	}
	s.doMutating(w, func() (int, any) {
		o, e := s.sim.CreateOrder(req.Amount, req.Currency, req.Receipt)
		return result(o, e)
	})
}

func (s *Server) getOrder(w http.ResponseWriter, r *http.Request) {
	s.do(w, func() (int, any) {
		if o, ok := s.sim.Order(r.PathValue("id")); ok {
			return http.StatusOK, o
		}
		return http.StatusBadRequest, notFound("order")
	})
}

func (s *Server) getPayment(w http.ResponseWriter, r *http.Request) {
	s.do(w, func() (int, any) {
		if p, ok := s.sim.Payment(r.PathValue("id")); ok {
			return http.StatusOK, p
		}
		return http.StatusBadRequest, notFound("payment")
	})
}

type captureReq struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

func (s *Server) capture(w http.ResponseWriter, r *http.Request) {
	var req captureReq
	if !decode(w, r, &req) {
		return
	}
	s.doMutating(w, func() (int, any) {
		p, e := s.sim.Capture(r.PathValue("id"), req.Amount, req.Currency)
		return result(p, e)
	})
}

type refundReq struct {
	Amount int64  `json:"amount"`
	Speed  string `json:"speed"`
}

func (s *Server) refund(w http.ResponseWriter, r *http.Request) {
	var req refundReq
	if !decode(w, r, &req) {
		return
	}
	s.doMutating(w, func() (int, any) {
		rf, e := s.sim.CreateRefund(r.PathValue("id"), req.Amount, req.Speed)
		return result(rf, e)
	})
}

func (s *Server) getRefund(w http.ResponseWriter, r *http.Request) {
	s.do(w, func() (int, any) {
		if rf, ok := s.sim.Refund(r.PathValue("id")); ok {
			return http.StatusOK, rf
		}
		return http.StatusBadRequest, notFound("refund")
	})
}

// ---- Harness/customer control handlers ---------------------------------

type createPaymentReq struct {
	OrderID string `json:"order_id"`
	VPA     string `json:"vpa"`
}

func (s *Server) createPayment(w http.ResponseWriter, r *http.Request) {
	var req createPaymentReq
	if !decode(w, r, &req) {
		return
	}
	s.do(w, func() (int, any) {
		p, e := s.sim.CreatePayment(req.OrderID, req.VPA)
		return result(p, e)
	})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	s.do(w, func() (int, any) {
		p, e := s.sim.Authorize(r.PathValue("id"))
		return result(p, e)
	})
}

type failReq struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request) {
	var req failReq
	if !decode(w, r, &req) {
		return
	}
	if req.Code == "" {
		req.Code = "BAD_REQUEST_PAYMENT_FAILED"
	}
	s.do(w, func() (int, any) {
		p, e := s.sim.Fail(r.PathValue("id"), req.Code, req.Reason)
		return result(p, e)
	})
}

type disputeReq struct {
	Amount int64 `json:"amount"`
}

func (s *Server) dispute(w http.ResponseWriter, r *http.Request) {
	var req disputeReq
	if !decode(w, r, &req) {
		return
	}
	s.do(w, func() (int, any) {
		d, e := s.sim.RaiseDispute(r.PathValue("id"), req.Amount)
		return result(d, e)
	})
}

type resolveReq struct {
	Won bool `json:"won"`
}

func (s *Server) resolveDispute(w http.ResponseWriter, r *http.Request) {
	var req resolveReq
	if !decode(w, r, &req) {
		return
	}
	s.do(w, func() (int, any) {
		d, e := s.sim.ResolveDispute(r.PathValue("id"), req.Won)
		return result(d, e)
	})
}

type advanceReq struct {
	MS int64 `json:"ms"`
}

func (s *Server) advance(w http.ResponseWriter, r *http.Request) {
	var req advanceReq
	if !decode(w, r, &req) {
		return
	}
	s.do(w, func() (int, any) {
		to := s.eng.Now().Add(time.Duration(req.MS) * time.Millisecond)
		s.eng.Advance(to)
		return http.StatusOK, map[string]any{"now_ms": int64(time.Duration(s.eng.Now()) / time.Millisecond)}
	})
}

func (s *Server) getTime(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ms := int64(time.Duration(s.eng.Now()) / time.Millisecond)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"now_ms": ms})
}

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	names := s.sink.Names()
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"count": len(names), "events": names})
}

// ---- helpers ------------------------------------------------------------

// result turns an (entity, *APIError) operation result into (status, body).
func result(entity any, e *APIError) (int, any) {
	if e != nil {
		return http.StatusBadRequest, errorResponse{Error: *e}
	}
	return http.StatusOK, entity
}

func notFound(kind string) errorResponse {
	return errorResponse{Error: APIError{Code: errBadRequest, Description: "The requested " + kind + " does not exist"}}
}

// decode reads a JSON body into v, writing a 400 and returning false on failure.
// An empty body is allowed (v keeps its zero value) for action endpoints.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, &APIError{Code: errBadRequest, Description: "cannot read request body"})
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeErr(w, http.StatusBadRequest, &APIError{Code: errBadRequest, Description: "invalid JSON body"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, e *APIError) {
	writeJSON(w, status, errorResponse{Error: *e})
}

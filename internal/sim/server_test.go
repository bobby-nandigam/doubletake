package sim

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/bobby-nandigam/doubletake/internal/core"
)

// apiClient is a tiny helper that talks to the test server with Basic auth.
type apiClient struct {
	t    *testing.T
	base string
	cfg  Config
}

func (c *apiClient) call(method, path string, body any, auth bool) (int, map[string]any) {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		c.t.Fatal(err)
	}
	if auth {
		req.SetBasicAuth(c.cfg.KeyID, c.cfg.KeySecret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	raw, _ := io.ReadAll(resp.Body)
	if len(raw) > 0 {
		json.Unmarshal(raw, &m)
	}
	return resp.StatusCode, m
}

func TestServerFullFlow(t *testing.T) {
	eng := core.New(7)
	cfg := DefaultConfig()
	srv := NewServer(eng, cfg, "")
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c := &apiClient{t: t, base: ts.URL, cfg: cfg}

	// Auth is enforced on the Razorpay surface.
	if code, _ := c.call("POST", "/v1/orders", map[string]any{"amount": 50000}, false); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated order create: got %d, want 401", code)
	}

	// Create order.
	code, order := c.call("POST", "/v1/orders", map[string]any{"amount": 50000, "currency": "INR", "receipt": "r1"}, true)
	if code != 200 || order["status"] != "created" || order["entity"] != "order" {
		t.Fatalf("create order: code=%d body=%v", code, order)
	}
	orderID, _ := order["id"].(string)

	// Customer initiates + authorizes the UPI payment via the control surface.
	_, pay := c.call("POST", "/_sim/payments", map[string]any{"order_id": orderID, "vpa": "cust@upi"}, false)
	payID, _ := pay["id"].(string)
	if payID == "" {
		t.Fatalf("no payment id: %v", pay)
	}
	c.call("POST", "/_sim/payments/"+payID+"/authorize", nil, false)

	// Merchant captures.
	code, captured := c.call("POST", "/v1/payments/"+payID+"/capture", map[string]any{"amount": 50000, "currency": "INR"}, true)
	if code != 200 || captured["status"] != "captured" {
		t.Fatalf("capture: code=%d body=%v", code, captured)
	}

	// Fetch payment status.
	_, fetched := c.call("GET", "/v1/payments/"+payID, nil, true)
	if fetched["status"] != "captured" {
		t.Fatalf("fetch status = %v, want captured", fetched["status"])
	}

	// Double capture is rejected with a Razorpay-style error envelope.
	code, dup := c.call("POST", "/v1/payments/"+payID+"/capture", map[string]any{"amount": 50000, "currency": "INR"}, true)
	if code != 400 || dup["error"] == nil {
		t.Fatalf("double capture: code=%d body=%v", code, dup)
	}

	// Refund.
	code, refund := c.call("POST", "/v1/payments/"+payID+"/refund", map[string]any{"amount": 50000}, true)
	if code != 200 || refund["status"] != "processed" {
		t.Fatalf("refund: code=%d body=%v", code, refund)
	}

	// Webhook log reflects the lifecycle.
	_, hooks := c.call("GET", "/_sim/webhooks", nil, false)
	if n, _ := hooks["count"].(float64); int(n) < 5 {
		t.Fatalf("expected >=5 webhooks, got %v", hooks["count"])
	}
}

// TestServerDeliversSignedWebhooks verifies the server POSTs webhooks to the
// merchant endpoint with a valid X-Razorpay-Signature over the exact body.
func TestServerDeliversSignedWebhooks(t *testing.T) {
	cfg := DefaultConfig()

	var mu sync.Mutex
	var got []string
	var bad int
	merchant := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig := r.Header.Get("X-Razorpay-Signature")
		mu.Lock()
		if VerifyBody(cfg.WebhookSecret, body, sig) {
			var env map[string]any
			json.Unmarshal(body, &env)
			got = append(got, env["event"].(string))
		} else {
			bad++
		}
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer merchant.Close()

	eng := core.New(3)
	srv := NewServer(eng, cfg, merchant.URL)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c := &apiClient{t: t, base: ts.URL, cfg: cfg}

	_, order := c.call("POST", "/v1/orders", map[string]any{"amount": 20000}, true)
	orderID := order["id"].(string)
	_, pay := c.call("POST", "/_sim/payments", map[string]any{"order_id": orderID, "vpa": "x@upi"}, false)
	payID := pay["id"].(string)
	c.call("POST", "/_sim/payments/"+payID+"/authorize", nil, false)
	c.call("POST", "/v1/payments/"+payID+"/capture", map[string]any{"amount": 20000, "currency": "INR"}, true)

	mu.Lock()
	defer mu.Unlock()
	if bad != 0 {
		t.Fatalf("%d webhooks had invalid signatures", bad)
	}
	if len(got) < 3 {
		t.Fatalf("merchant received %v, expected authorized+captured+order.paid", got)
	}
}

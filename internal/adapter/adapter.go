// Package adapter observes an unmodified merchant application's own view of an
// order, so the checker can compare it against the simulator's ground truth
// (invariant I7, and the fulfilment/refund invariants I1–I4). The merchant runs
// untouched, pointed at the sim's base URL; the only integration DOUBLETAKE asks
// for is a way to read back four facts per order.
package adapter

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Observation is the merchant's own account of one order. These four fields are
// the minimum needed to check money/state consistency:
//
//   - Status         the merchant's order status (e.g. "paid", "pending").
//   - FulfilledCount how many times the merchant fulfilled/shipped it. The
//     correct value is 0 or 1; 2+ means goods were handed over more than once.
//   - RefundTotal    total paise the merchant believes it has refunded.
type Observation struct {
	OrderID        string `json:"order_id"`
	Status         string `json:"status"`
	FulfilledCount int    `json:"fulfilled_count"`
	RefundTotal    int64  `json:"refund_total"`
}

// Adapter reads a merchant's Observation for an order key. key is whatever the
// merchant indexes by — its own order id, cart id, or the Razorpay order id —
// as configured for the run.
type Adapter interface {
	Observe(key string) (Observation, error)
}

// ---- HTTP adapter -------------------------------------------------------

// HTTPAdapter observes via an HTTP endpoint the merchant (or a thin shim)
// exposes, returning the Observation as JSON. URL may contain the placeholder
// "{key}", which is replaced by the order key; otherwise the key is appended.
type HTTPAdapter struct {
	URL    string
	Client *http.Client
}

// NewHTTPAdapter builds an HTTPAdapter with a sensible default client.
func NewHTTPAdapter(url string) *HTTPAdapter {
	return &HTTPAdapter{URL: url, Client: &http.Client{Timeout: 5 * time.Second}}
}

// Observe fetches and decodes the merchant's Observation.
func (a *HTTPAdapter) Observe(key string) (Observation, error) {
	url := a.URL
	if strings.Contains(url, "{key}") {
		url = strings.ReplaceAll(url, "{key}", key)
	} else {
		url = strings.TrimRight(url, "/") + "/" + key
	}
	resp, err := a.Client.Get(url)
	if err != nil {
		return Observation{}, fmt.Errorf("adapter: GET %s: %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return Observation{}, fmt.Errorf("adapter: GET %s returned %d: %s", url, resp.StatusCode, body)
	}
	var o Observation
	if err := json.Unmarshal(body, &o); err != nil {
		return Observation{}, fmt.Errorf("adapter: decoding observation: %w", err)
	}
	if o.OrderID == "" {
		o.OrderID = key
	}
	return o, nil
}

// ---- SQL adapter --------------------------------------------------------

// Row is the subset of *sql.Row the SQL adapter needs. It keeps the adapter
// unit-testable without a live database driver.
type Row interface {
	Scan(dest ...any) error
}

// QueryFunc runs a single-row query and returns a scannable Row. In production
// this wraps (*sql.DB).QueryRow; in tests it returns a fake.
type QueryFunc func(query string, args ...any) Row

// SQLAdapter observes by running a merchant-provided query that selects, in
// order, (order_id, status, fulfilled_count, refund_total) for the key.
type SQLAdapter struct {
	Query string
	Q     QueryFunc
}

// FromDB builds a SQLAdapter backed by a real *sql.DB. The query must select the
// four observation columns in order and take the key as its single parameter.
func FromDB(db *sql.DB, query string) *SQLAdapter {
	return &SQLAdapter{
		Query: query,
		Q:     func(q string, args ...any) Row { return db.QueryRow(q, args...) },
	}
}

// Observe runs the configured query and scans one Observation.
func (a *SQLAdapter) Observe(key string) (Observation, error) {
	var o Observation
	err := a.Q(a.Query, key).Scan(&o.OrderID, &o.Status, &o.FulfilledCount, &o.RefundTotal)
	if err != nil {
		return Observation{}, fmt.Errorf("adapter: query for %q: %w", key, err)
	}
	return o, nil
}

// ---- Mock adapter -------------------------------------------------------

// MockAdapter is an in-memory Adapter for tests and for the in-process harness
// used before real zoo apps are wired in (M4).
type MockAdapter struct {
	Obs map[string]Observation
}

// NewMockAdapter returns an empty MockAdapter.
func NewMockAdapter() *MockAdapter { return &MockAdapter{Obs: map[string]Observation{}} }

// Set records an observation for key.
func (m *MockAdapter) Set(key string, o Observation) {
	o.OrderID = key
	m.Obs[key] = o
}

// Observe returns the stored observation, or an error if unknown.
func (m *MockAdapter) Observe(key string) (Observation, error) {
	o, ok := m.Obs[key]
	if !ok {
		return Observation{}, fmt.Errorf("adapter: no observation for %q", key)
	}
	return o, nil
}

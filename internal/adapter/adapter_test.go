package adapter

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPAdapter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Path carries the key: /orders/CART-7
		if r.URL.Path != "/orders/CART-7" {
			http.Error(w, "bad path "+r.URL.Path, 404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"order_id":"order_abc","status":"fulfilled","fulfilled_count":1,"refund_total":2500}`)
	}))
	defer ts.Close()

	a := NewHTTPAdapter(ts.URL + "/orders")
	o, err := a.Observe("CART-7")
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != "fulfilled" || o.FulfilledCount != 1 || o.RefundTotal != 2500 || o.OrderID != "order_abc" {
		t.Fatalf("unexpected observation: %+v", o)
	}
}

func TestHTTPAdapterPlaceholder(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state/K9/json" {
			http.Error(w, "bad path", 404)
			return
		}
		fmt.Fprint(w, `{"status":"paid","fulfilled_count":2}`)
	}))
	defer ts.Close()

	a := NewHTTPAdapter(ts.URL + "/state/{key}/json")
	o, err := a.Observe("K9")
	if err != nil {
		t.Fatal(err)
	}
	if o.FulfilledCount != 2 || o.OrderID != "K9" { // OrderID defaults to key
		t.Fatalf("unexpected: %+v", o)
	}
}

func TestHTTPAdapterError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", 500)
	}))
	defer ts.Close()
	if _, err := NewHTTPAdapter(ts.URL).Observe("x"); err == nil {
		t.Fatal("expected error on 500")
	}
}

// fakeRow implements Row over a fixed set of values.
type fakeRow struct {
	vals []any
	err  error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = r.vals[i].(string)
		case *int:
			*d = r.vals[i].(int)
		case *int64:
			*d = r.vals[i].(int64)
		}
	}
	return nil
}

func TestSQLAdapter(t *testing.T) {
	var gotQuery string
	var gotArg any
	a := &SQLAdapter{
		Query: "SELECT order_id,status,fulfilled_count,refund_total FROM orders WHERE cart=$1",
		Q: func(q string, args ...any) Row {
			gotQuery = q
			gotArg = args[0]
			return fakeRow{vals: []any{"order_z", "paid", 1, int64(0)}}
		},
	}
	o, err := a.Observe("CART-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotArg != "CART-1" || gotQuery == "" {
		t.Fatalf("query not passed through: q=%q arg=%v", gotQuery, gotArg)
	}
	if o.OrderID != "order_z" || o.Status != "paid" || o.FulfilledCount != 1 {
		t.Fatalf("unexpected: %+v", o)
	}
}

func TestSQLAdapterError(t *testing.T) {
	a := &SQLAdapter{Q: func(string, ...any) Row { return fakeRow{err: errors.New("no rows")} }}
	if _, err := a.Observe("x"); err == nil {
		t.Fatal("expected scan error to propagate")
	}
}

func TestMockAdapter(t *testing.T) {
	m := NewMockAdapter()
	m.Set("c1", Observation{Status: "paid", FulfilledCount: 1})
	o, err := m.Observe("c1")
	if err != nil || o.FulfilledCount != 1 || o.OrderID != "c1" {
		t.Fatalf("mock: %+v err=%v", o, err)
	}
	if _, err := m.Observe("missing"); err == nil {
		t.Fatal("expected error for unknown key")
	}
}

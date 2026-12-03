// Package httpzoo runs a merchant integration as a real, separate OS process in
// another language (Python or Node), driven over real HTTP against the
// simulator's HTTP server. It proves the invariant violations DOUBLETAKE finds
// in its in-process Go zoo are not Go artifacts: the same bug, written in
// Python or Node, is caught the same way.
//
// The merchant app is dependency-free and configured entirely through
// environment variables (see apps/python/merchant.py and apps/node/merchant.js).
package httpzoo

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"time"

	"github.com/bobby-nandigam/doubletake/internal/adapter"
	"github.com/bobby-nandigam/doubletake/internal/check"
	"github.com/bobby-nandigam/doubletake/internal/core"
	"github.com/bobby-nandigam/doubletake/internal/sim"
)

// Config describes one cross-process run.
type Config struct {
	Seed         uint64
	MerchantArgs []string          // argv for the app, e.g. {"python3", "apps/python/merchant.py"}
	Env          map[string]string // extra env (VERIFY_WEBHOOK, IDEMPOTENT, FULFIL_ON_WEBHOOK)
	ForgeryProbe bool              // also deliver a forged webhook to a probe order (for I6)
}

// Result is the checker's verdict plus the merchant's captured stderr (for
// debugging a failed run).
type Result struct {
	Violations []check.Violation
	Stderr     string
}

// Run brings up the sim and the merchant subprocess, drives the scenario, runs
// the checker, and tears everything down.
func Run(cfg Config) (Result, error) {
	mport, err := freePort()
	if err != nil {
		return Result{}, err
	}
	merchantBase := fmt.Sprintf("http://127.0.0.1:%d", mport)

	eng := core.New(cfg.Seed)
	simCfg := sim.DefaultConfig()
	srv := sim.NewServer(eng, simCfg, merchantBase+"/webhook")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Result{}, err
	}
	simBase := "http://" + ln.Addr().String()
	httpSrv := &http.Server{Handler: srv}
	go httpSrv.Serve(ln)
	defer httpSrv.Shutdown(context.Background())

	// Launch the merchant process.
	var stderr syncBuffer
	cmd := exec.Command(cfg.MerchantArgs[0], cfg.MerchantArgs[1:]...)
	cmd.Stderr = &stderr
	cmd.Env = mergeEnv(map[string]string{
		"SIM_BASE":       simBase,
		"KEY_ID":         simCfg.KeyID,
		"KEY_SECRET":     simCfg.KeySecret,
		"WEBHOOK_SECRET": simCfg.WebhookSecret,
		"PORT":           fmt.Sprintf("%d", mport),
	}, cfg.Env)
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("starting merchant: %w", err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()

	if err := waitHealthy(merchantBase+"/healthz", 5*time.Second); err != nil {
		return Result{Stderr: stderr.String()}, fmt.Errorf("merchant did not become healthy: %w", err)
	}

	cl := &httpClient{key: simCfg.KeyID, secret: simCfg.KeySecret}

	// --- main order: checkout -> pay -> capture (sim POSTs webhooks) ---
	var views []check.OrderView
	co, err := cl.post(merchantBase+"/checkout", false, map[string]any{"cart": "CART-1", "amount": 50000})
	if err != nil {
		return Result{Stderr: stderr.String()}, err
	}
	orderID, _ := co["order_id"].(string)

	pay, _ := cl.post(simBase+"/_sim/payments", false, map[string]any{"order_id": orderID, "vpa": "c@upi"})
	payID, _ := pay["id"].(string)
	cl.post(simBase+"/_sim/payments/"+payID+"/authorize", false, nil)
	// Capture is a blocking call: by the time it returns, the sim has already
	// POSTed payment.captured and order.paid to the merchant.
	cl.post(simBase+"/v1/payments/"+payID+"/capture", true, map[string]any{"amount": 50000, "currency": "INR"})

	obs := adapter.NewHTTPAdapter(merchantBase + "/observe?cart={key}")
	o1, err := obs.Observe("CART-1")
	if err != nil {
		return Result{Stderr: stderr.String()}, err
	}
	o1.OrderID = orderID
	views = append(views, check.OrderView{OrderID: orderID, Obs: o1})

	// --- optional forgery probe (I6): a forged webhook for a fresh order ---
	if cfg.ForgeryProbe {
		fco, _ := cl.post(merchantBase+"/checkout", false, map[string]any{"cart": "CART-FORGE", "amount": 50000})
		fOrder, _ := fco["order_id"].(string)
		cl.postRaw(merchantBase+"/webhook", forgedWebhook(fOrder), "0000forgednotvalid0000")
		fo, _ := obs.Observe("CART-FORGE")
		fo.OrderID = fOrder
		views = append(views, check.OrderView{OrderID: fOrder, Obs: fo, ForgeryTarget: true})
	}

	return Result{
		Violations: check.Check(check.Run{Seed: cfg.Seed, Sim: srv.Sim(), History: eng.History(), Orders: views}),
		Stderr:     stderr.String(),
	}, nil
}

// forgedWebhook builds a payment.captured body for orderID (to be sent with an
// invalid signature).
func forgedWebhook(orderID string) []byte {
	raw, _ := json.Marshal(map[string]any{
		"event": "payment.captured",
		"payload": map[string]any{
			"payment": map[string]any{"entity": map[string]any{"id": "pay_forged", "order_id": orderID}},
		},
	})
	return raw
}

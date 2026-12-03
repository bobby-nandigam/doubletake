#!/usr/bin/env python3
"""A tiny, dependency-free reference merchant integration for DOUBLETAKE.

It behaves like a real Razorpay integration: it creates orders against the
simulator, receives webhooks, and fulfils orders. Three environment switches
turn it from correct into one of the classic buggy integrations, so the Go
harness can prove DOUBLETAKE catches the same bug in Python that it catches in
its in-process Go zoo:

  VERIFY_WEBHOOK=0   -> acts on webhooks without checking the signature (I6)
  IDEMPOTENT=0       -> fulfils on every event, so a duplicate double-fulfils (I3)
  FULFIL_ON_WEBHOOK=0-> ignores the webhook (orphans closed-tab orders) (I1)

Only the Python standard library is used.
"""
import base64
import hashlib
import hmac
import json
import os
import threading
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse, parse_qs

SIM = os.environ["SIM_BASE"]
KEY_ID = os.environ["KEY_ID"]
KEY_SECRET = os.environ["KEY_SECRET"]
WEBHOOK_SECRET = os.environ["WEBHOOK_SECRET"]
PORT = int(os.environ["PORT"])
VERIFY_WEBHOOK = os.environ.get("VERIFY_WEBHOOK", "1") == "1"
IDEMPOTENT = os.environ.get("IDEMPOTENT", "1") == "1"
FULFIL_ON_WEBHOOK = os.environ.get("FULFIL_ON_WEBHOOK", "1") == "1"

state = {}       # cart -> {order_id, status, fulfilled, refund_total}
by_order = {}    # order_id -> cart
lock = threading.Lock()


def sim_post(path, body):
    data = json.dumps(body).encode()
    req = urllib.request.Request(SIM + path, data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    token = base64.b64encode(f"{KEY_ID}:{KEY_SECRET}".encode()).decode()
    req.add_header("Authorization", "Basic " + token)
    with urllib.request.urlopen(req, timeout=5) as r:
        return json.loads(r.read())


def fulfil(order_id, via):
    with lock:
        cart = by_order.get(order_id)
        if cart is None:
            return
        st = state[cart]
        if IDEMPOTENT and st["fulfilled"] > 0:
            return
        st["fulfilled"] += 1
        st["status"] = "fulfilled"


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a):  # keep the test output quiet
        pass

    def _send(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _read(self):
        n = int(self.headers.get("Content-Length", 0))
        return self.rfile.read(n) if n else b""

    def do_GET(self):
        u = urlparse(self.path)
        if u.path == "/healthz":
            self._send(200, {"ok": True})
            return
        if u.path == "/observe":
            cart = parse_qs(u.query).get("cart", [""])[0]
            st = state.get(cart, {"order_id": cart, "status": "", "fulfilled": 0, "refund_total": 0})
            self._send(200, {
                "order_id": st["order_id"], "status": st["status"],
                "fulfilled_count": st["fulfilled"], "refund_total": st["refund_total"],
            })
            return
        self._send(404, {"error": "not found"})

    def do_POST(self):
        u = urlparse(self.path)
        raw = self._read()
        if u.path == "/checkout":
            req = json.loads(raw or b"{}")
            order = sim_post("/v1/orders", {
                "amount": req["amount"], "currency": "INR", "receipt": req["cart"],
            })
            with lock:
                state[req["cart"]] = {"order_id": order["id"], "status": "created",
                                      "fulfilled": 0, "refund_total": 0}
                by_order[order["id"]] = req["cart"]
            self._send(200, {"order_id": order["id"]})
            return
        if u.path == "/webhook":
            sig = self.headers.get("X-Razorpay-Signature", "")
            if VERIFY_WEBHOOK:
                expected = hmac.new(WEBHOOK_SECRET.encode(), raw, hashlib.sha256).hexdigest()
                if not hmac.compare_digest(expected, sig):
                    self._send(400, {"error": "bad signature"})
                    return
            ev = json.loads(raw or b"{}")
            name = ev.get("event", "")
            payload = ev.get("payload", {})
            if name in ("payment.captured", "order.paid") and FULFIL_ON_WEBHOOK:
                oid = payload.get("payment", {}).get("entity", {}).get("order_id", "")
                fulfil(oid, "webhook")
            elif name == "refund.processed":
                ent = payload.get("refund", {}).get("entity", {})
                pid = ent.get("payment_id", "")
                # map payment -> cart is not tracked here; refunds are rare in our
                # demos, so we attribute by scanning orders we know.
                with lock:
                    for cart, st in state.items():
                        if st.get("payment_id") == pid:
                            st["refund_total"] += ent.get("amount", 0)
            self._send(200, {"ok": True})
            return
        self._send(404, {"error": "not found"})


if __name__ == "__main__":
    srv = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    srv.serve_forever()

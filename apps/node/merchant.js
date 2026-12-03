#!/usr/bin/env node
// A tiny, dependency-free reference merchant integration for DOUBLETAKE, the
// Node twin of apps/python/merchant.py. Same contract, same environment
// switches, so the Go harness proves the same bug is caught in Node too:
//
//   VERIFY_WEBHOOK=0    -> trusts unsigned webhooks (I6)
//   IDEMPOTENT=0        -> double-fulfils on duplicate events (I3)
//   FULFIL_ON_WEBHOOK=0 -> ignores the webhook, orphaning closed-tab orders (I1)
//
// Only the Node standard library is used.
'use strict';
const http = require('http');
const crypto = require('crypto');

const SIM = process.env.SIM_BASE;
const KEY_ID = process.env.KEY_ID;
const KEY_SECRET = process.env.KEY_SECRET;
const WEBHOOK_SECRET = process.env.WEBHOOK_SECRET;
const PORT = parseInt(process.env.PORT, 10);
const VERIFY_WEBHOOK = (process.env.VERIFY_WEBHOOK || '1') === '1';
const IDEMPOTENT = (process.env.IDEMPOTENT || '1') === '1';
const FULFIL_ON_WEBHOOK = (process.env.FULFIL_ON_WEBHOOK || '1') === '1';

const state = new Map();    // cart -> {order_id,status,fulfilled,refund_total}
const byOrder = new Map();  // order_id -> cart

function simPost(path, body) {
  return new Promise((resolve, reject) => {
    const data = Buffer.from(JSON.stringify(body));
    const u = new URL(SIM + path);
    const auth = Buffer.from(`${KEY_ID}:${KEY_SECRET}`).toString('base64');
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname, method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Content-Length': data.length,
        'Authorization': 'Basic ' + auth,
      },
    }, (res) => {
      let b = '';
      res.on('data', (c) => (b += c));
      res.on('end', () => resolve(JSON.parse(b)));
    });
    req.on('error', reject);
    req.write(data);
    req.end();
  });
}

function fulfil(orderID) {
  const cart = byOrder.get(orderID);
  if (cart === undefined) return;
  const st = state.get(cart);
  if (IDEMPOTENT && st.fulfilled > 0) return;
  st.fulfilled += 1;
  st.status = 'fulfilled';
}

function sendJSON(res, code, obj) {
  const body = Buffer.from(JSON.stringify(obj));
  res.writeHead(code, { 'Content-Type': 'application/json', 'Content-Length': body.length });
  res.end(body);
}

function readBody(req) {
  return new Promise((resolve) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => resolve(Buffer.concat(chunks)));
  });
}

const server = http.createServer(async (req, res) => {
  const u = new URL(req.url, 'http://x');
  if (req.method === 'GET' && u.pathname === '/healthz') return sendJSON(res, 200, { ok: true });
  if (req.method === 'GET' && u.pathname === '/observe') {
    const cart = u.searchParams.get('cart') || '';
    const st = state.get(cart) || { order_id: cart, status: '', fulfilled: 0, refund_total: 0 };
    return sendJSON(res, 200, {
      order_id: st.order_id, status: st.status,
      fulfilled_count: st.fulfilled, refund_total: st.refund_total,
    });
  }
  if (req.method === 'POST' && u.pathname === '/checkout') {
    const body = JSON.parse((await readBody(req)).toString() || '{}');
    const order = await simPost('/v1/orders', { amount: body.amount, currency: 'INR', receipt: body.cart });
    state.set(body.cart, { order_id: order.id, status: 'created', fulfilled: 0, refund_total: 0 });
    byOrder.set(order.id, body.cart);
    return sendJSON(res, 200, { order_id: order.id });
  }
  if (req.method === 'POST' && u.pathname === '/webhook') {
    const raw = await readBody(req);
    if (VERIFY_WEBHOOK) {
      const expected = crypto.createHmac('sha256', WEBHOOK_SECRET).update(raw).digest('hex');
      const got = req.headers['x-razorpay-signature'] || '';
      const ok = expected.length === got.length &&
        crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(got));
      if (!ok) return sendJSON(res, 400, { error: 'bad signature' });
    }
    const ev = JSON.parse(raw.toString() || '{}');
    const name = ev.event || '';
    const payload = ev.payload || {};
    if ((name === 'payment.captured' || name === 'order.paid') && FULFIL_ON_WEBHOOK) {
      const oid = (((payload.payment || {}).entity) || {}).order_id || '';
      fulfil(oid);
    }
    return sendJSON(res, 200, { ok: true });
  }
  sendJSON(res, 404, { error: 'not found' });
});

server.listen(PORT, '127.0.0.1');

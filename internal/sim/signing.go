package sim

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Signing reproduces the two HMAC-SHA256 schemes a Razorpay integration must
// verify. Getting these byte-exact matters: invariant I6 (the merchant must
// reject unsigned or invalid-signature webhooks and callbacks) is only
// meaningful if DOUBLETAKE signs exactly the way Razorpay does.
//
// See DECISIONS.md D-010 (webhook signature) and D-011 (payment signature).

// SignBody returns the webhook signature Razorpay places in the
// X-Razorpay-Signature header: hex(HMAC_SHA256(secret, rawBody)). The merchant
// verifies by recomputing this over the *raw* request body — not a re-marshalled
// copy — so callers must sign and transmit the identical bytes.
func SignBody(secret string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyBody reports whether sig is the valid webhook signature for rawBody
// under secret, using a constant-time comparison. This is the check a correct
// merchant performs; the bug-zoo "no signature check" app omits it.
func VerifyBody(secret string, rawBody []byte, sig string) bool {
	expected := SignBody(secret, rawBody)
	return hmac.Equal([]byte(expected), []byte(sig))
}

// PaymentSignature returns the checkout-callback signature Razorpay computes for
// a successful payment: hex(HMAC_SHA256(keySecret, orderID + "|" + paymentID)).
// The merchant's browser receives razorpay_order_id, razorpay_payment_id and
// razorpay_signature and must verify this on the server before trusting the
// payment. The "client-callback trust" bug-zoo app skips it.
func PaymentSignature(keySecret, orderID, paymentID string) string {
	mac := hmac.New(sha256.New, []byte(keySecret))
	mac.Write([]byte(orderID + "|" + paymentID))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyPaymentSignature reports whether sig matches for (orderID, paymentID)
// under keySecret, in constant time.
func VerifyPaymentSignature(keySecret, orderID, paymentID, sig string) bool {
	expected := PaymentSignature(keySecret, orderID, paymentID)
	return hmac.Equal([]byte(expected), []byte(sig))
}

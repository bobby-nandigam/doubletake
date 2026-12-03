package sim

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// TestSignBodyMatchesHMAC cross-checks SignBody against an independent HMAC
// computation. This catches argument-order mistakes (signing the secret with
// the body as key, say) that a round-trip-only test would miss.
func TestSignBodyMatchesHMAC(t *testing.T) {
	secret := "whsec_doubletake_test"
	body := []byte(`{"event":"payment.captured","x":1}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))

	if got := SignBody(secret, body); got != want {
		t.Fatalf("SignBody = %s, want %s", got, want)
	}
	if len(SignBody(secret, body)) != 64 {
		t.Fatalf("expected 64 hex chars")
	}
}

func TestVerifyBody(t *testing.T) {
	secret := "whsec_doubletake_test"
	body := []byte(`{"event":"refund.processed"}`)
	sig := SignBody(secret, body)

	if !VerifyBody(secret, body, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyBody("wrong_secret", body, sig) {
		t.Fatal("wrong secret accepted")
	}
	if VerifyBody(secret, append(body, ' '), sig) {
		t.Fatal("tampered body accepted")
	}
	if VerifyBody(secret, body, sig[:63]+"0") {
		t.Fatal("tampered signature accepted")
	}
}

// TestPaymentSignature checks the checkout-callback scheme is order-sensitive
// (order_id|payment_id, not the reverse) and verifiable.
func TestPaymentSignature(t *testing.T) {
	key := "keysec_doubletake_test"
	sig := PaymentSignature(key, "order_ABC", "pay_XYZ")

	if !VerifyPaymentSignature(key, "order_ABC", "pay_XYZ", sig) {
		t.Fatal("valid payment signature rejected")
	}
	if VerifyPaymentSignature(key, "pay_XYZ", "order_ABC", sig) {
		t.Fatal("swapped order/payment ids accepted — separator/order wrong")
	}
	if VerifyPaymentSignature("other", "order_ABC", "pay_XYZ", sig) {
		t.Fatal("wrong key accepted")
	}
}

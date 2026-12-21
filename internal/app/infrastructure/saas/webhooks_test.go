package saas

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func makeHeaderMap(h map[string]string) func(string) string {
	return func(k string) string {
		if h == nil {
			return ""
		}
		return h[k]
	}
}

func signCustomHMAC(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func signWompiChecksum(secret string, props []string, timestamp int64, data map[string]interface{}) string {
	var raw string
	for _, p := range props {
		raw += formatWompiVal(lookupDotted(data, p))
	}
	raw += fmt.Sprintf("%d%s", timestamp, secret)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func signStripeHeader(secret string, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

func TestVerifyAndParsePaymentWebhook_WompiNative(t *testing.T) {
	secret := "test_events_secret_wompi"
	ts := int64(1734720000)
	props := []string{"transaction.id", "transaction.status", "transaction.amount_in_cents"}
	data := map[string]interface{}{
		"transaction": map[string]interface{}{
			"id":              "wmp-tx-001",
			"status":          "APPROVED",
			"reference":       "SAAS-INV-42",
			"amount_in_cents": float64(49900000),
		},
	}
	checksum := signWompiChecksum(secret, props, ts, data)
	body, _ := json.Marshal(map[string]interface{}{
		"event":     "transaction.updated",
		"timestamp": ts,
		"data":      data,
		"signature": map[string]interface{}{
			"properties": props,
			"checksum":   checksum,
		},
	})

	// Valid checksum via body
	evt, err := VerifyAndParsePaymentWebhook(secret, "", "", makeHeaderMap(nil), body)
	if err != nil {
		t.Fatalf("expected valid wompi webhook, got err: %v", err)
	}
	if evt.Gateway != "wompi" || evt.Status != "paid" || evt.InvoiceNumber != "SAAS-INV-42" || evt.ExternalRef != "wmp-tx-001" {
		t.Fatalf("unexpected parsed event: %+v", evt)
	}

	// Valid checksum via header X-Event-Checksum
	evt2, err := VerifyAndParsePaymentWebhook(secret, "", "", makeHeaderMap(map[string]string{"X-Event-Checksum": checksum}), body)
	if err != nil || evt2.Status != "paid" {
		t.Fatalf("expected header checksum valid, got evt=%+v err=%v", evt2, err)
	}

	// Invalid checksum via header must fail
	_, err = VerifyAndParsePaymentWebhook(secret, "", "", makeHeaderMap(map[string]string{"X-Event-Checksum": "deadbeef"}), body)
	if !errors.Is(err, ErrWebhookSignatureInvalid) {
		t.Fatalf("expected ErrWebhookSignatureInvalid, got %v", err)
	}

	// Declined transaction normalizes to failed
	dataDeclined := map[string]interface{}{
		"transaction": map[string]interface{}{
			"id":              "wmp-tx-002",
			"status":          "DECLINED",
			"reference":       "SAAS-INV-43",
			"amount_in_cents": float64(19900000),
		},
	}
	declinedBody, _ := json.Marshal(map[string]interface{}{
		"event":     "transaction.updated",
		"timestamp": ts,
		"data":      dataDeclined,
		"signature": map[string]interface{}{
			"properties": props,
			"checksum":   signWompiChecksum(secret, props, ts, dataDeclined),
		},
	})
	evt3, err := VerifyAndParsePaymentWebhook(secret, "", "", makeHeaderMap(nil), declinedBody)
	if err != nil || evt3.Status != "failed" {
		t.Fatalf("expected declined->failed, got evt=%+v err=%v", evt3, err)
	}
}

func TestVerifyAndParsePaymentWebhook_StripeNative(t *testing.T) {
	secret := "whsec_test_stripe_123"
	ts := "1734720099"
	body, _ := json.Marshal(map[string]interface{}{
		"type": "checkout.session.completed",
		"data": map[string]interface{}{
			"object": map[string]interface{}{
				"id":                  "cs_test_999",
				"client_reference_id": "SAAS-INV-77",
				"payment_status":      "paid",
				"metadata":            map[string]string{"invoice_number": "SAAS-INV-77"},
			},
		},
	})

	sigHeader := signStripeHeader(secret, ts, body)
	evt, err := VerifyAndParsePaymentWebhook("", secret, "", makeHeaderMap(map[string]string{"Stripe-Signature": sigHeader}), body)
	if err != nil {
		t.Fatalf("expected valid stripe webhook, got err: %v", err)
	}
	if evt.Gateway != "stripe" || evt.Status != "paid" || evt.InvoiceNumber != "SAAS-INV-77" || evt.ExternalRef != "cs_test_999" {
		t.Fatalf("unexpected stripe event: %+v", evt)
	}

	// invoice.paid fallback via object.number
	invBody, _ := json.Marshal(map[string]interface{}{
		"type": "invoice.paid",
		"data": map[string]interface{}{
			"object": map[string]interface{}{
				"id":     "in_test_001",
				"number": "SAAS-INV-78",
			},
		},
	})
	evtInv, err := VerifyAndParsePaymentWebhook("", secret, "", makeHeaderMap(map[string]string{"Stripe-Signature": signStripeHeader(secret, ts, invBody)}), invBody)
	if err != nil || evtInv.Status != "paid" || evtInv.InvoiceNumber != "SAAS-INV-78" {
		t.Fatalf("unexpected stripe invoice.paid event: %+v err=%v", evtInv, err)
	}

	// Tampered signature must fail
	_, err = VerifyAndParsePaymentWebhook("", secret, "", makeHeaderMap(map[string]string{"Stripe-Signature": "t=1734720099,v1=0000"}), body)
	if !errors.Is(err, ErrWebhookSignatureInvalid) {
		t.Fatalf("expected ErrWebhookSignatureInvalid, got %v", err)
	}

	// Missing Stripe secret must fail closed
	_, err = VerifyAndParsePaymentWebhook("", "", "", makeHeaderMap(map[string]string{"Stripe-Signature": sigHeader}), body)
	if !errors.Is(err, ErrWebhookSignatureMissing) {
		t.Fatalf("expected ErrWebhookSignatureMissing when secret unset, got %v", err)
	}
}

func TestVerifyAndParsePaymentWebhook_CustomHMACAndMissing(t *testing.T) {
	secret := "custom_hmac_secret"
	body := []byte(`{"invoice_number":"SAAS-INV-90","status":"paid","gateway":"custom","external_ref":"ref-90"}`)
	sig := signCustomHMAC(secret, body)

	evt, err := VerifyAndParsePaymentWebhook("", "", secret, makeHeaderMap(map[string]string{"X-Payment-Signature": sig}), body)
	if err != nil {
		t.Fatalf("expected valid custom webhook, got err: %v", err)
	}
	if evt.Gateway != "custom" || evt.Status != "paid" || evt.InvoiceNumber != "SAAS-INV-90" {
		t.Fatalf("unexpected custom event: %+v", evt)
	}

	// Invalid HMAC signature
	_, err = VerifyAndParsePaymentWebhook("", "", secret, makeHeaderMap(map[string]string{"X-Payment-Signature": "invalid"}), body)
	if !errors.Is(err, ErrWebhookSignatureInvalid) {
		t.Fatalf("expected ErrWebhookSignatureInvalid, got %v", err)
	}

	// Valid signature but invalid payload (missing invoice_number)
	badBody := []byte(`{"status":"paid"}`)
	_, err = VerifyAndParsePaymentWebhook("", "", secret, makeHeaderMap(map[string]string{"X-Payment-Signature": signCustomHMAC(secret, badBody)}), badBody)
	if !errors.Is(err, ErrWebhookPayloadInvalid) {
		t.Fatalf("expected ErrWebhookPayloadInvalid, got %v", err)
	}

	// No signature at all
	_, err = VerifyAndParsePaymentWebhook("w", "s", "c", makeHeaderMap(nil), []byte(`{"hello":"world"}`))
	if !errors.Is(err, ErrWebhookSignatureMissing) {
		t.Fatalf("expected ErrWebhookSignatureMissing, got %v", err)
	}
}

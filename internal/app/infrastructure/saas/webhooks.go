package saas

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var (
	ErrWebhookSignatureMissing = errors.New("missing payment webhook signature")
	ErrWebhookSignatureInvalid = errors.New("invalid payment webhook signature")
	ErrWebhookPayloadInvalid   = errors.New("invalid payment webhook payload")
)

type ParsedPaymentEvent struct {
	InvoiceNumber string
	Status        string // normalized: "paid" | "failed" | "pending"
	Gateway       string // "wompi" | "stripe" | "custom"
	ExternalRef   string
}

// VerifyAndParsePaymentWebhook validates and parses webhooks from:
//  1. Wompi native events (signature.checksum / X-Event-Checksum + SHA-256 of property values + timestamp + events secret)
//  2. Stripe native events (Stripe-Signature: t=...,v1=... + HMAC-SHA256 of "t.rawBody")
//  3. Custom ProTrack webhooks (X-Payment-Signature + HMAC-SHA256 of rawBody)
func VerifyAndParsePaymentWebhook(
	wompiSecret string,
	stripeSecret string,
	customSecret string,
	getHeader func(string) string,
	rawBody []byte,
) (*ParsedPaymentEvent, error) {
	// 1. Stripe native webhook
	if stripeSig := strings.TrimSpace(getHeader("Stripe-Signature")); stripeSig != "" {
		return parseStripeWebhook(stripeSecret, stripeSig, rawBody)
	}

	// 2. Custom ProTrack HMAC webhook
	if customSig := strings.TrimSpace(getHeader("X-Payment-Signature")); customSig != "" {
		return parseCustomWebhook(customSecret, customSig, rawBody)
	}

	// 3. Wompi native webhook (header X-Event-Checksum or body signature.checksum)
	if wompiSecret != "" {
		var probe struct {
			Event     string `json:"event"`
			Timestamp int64  `json:"timestamp"`
			Signature struct {
				Properties []string `json:"properties"`
				Checksum   string   `json:"checksum"`
			} `json:"signature"`
			Data map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(rawBody, &probe); err == nil {
			checksum := strings.TrimSpace(getHeader("X-Event-Checksum"))
			if checksum == "" {
				checksum = strings.TrimSpace(probe.Signature.Checksum)
			}
			if checksum != "" && len(probe.Signature.Properties) > 0 && probe.Data != nil {
				return parseWompiWebhook(wompiSecret, checksum, probe.Timestamp, probe.Signature.Properties, probe.Data)
			}
		}
	}

	return nil, ErrWebhookSignatureMissing
}

func parseCustomWebhook(secret, sig string, rawBody []byte) (*ParsedPaymentEvent, error) {
	if secret == "" {
		return nil, ErrWebhookSignatureMissing
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(strings.ToLower(expected))) {
		return nil, ErrWebhookSignatureInvalid
	}

	var payload struct {
		InvoiceNumber string `json:"invoice_number"`
		Status        string `json:"status"`
		Gateway       string `json:"gateway"`
		ExternalRef   string `json:"external_ref"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil || payload.InvoiceNumber == "" {
		return nil, ErrWebhookPayloadInvalid
	}
	gw := payload.Gateway
	if gw == "" {
		gw = "custom"
	}
	st := "pending"
	if strings.EqualFold(payload.Status, "approved") || strings.EqualFold(payload.Status, "paid") {
		st = "paid"
	} else if strings.EqualFold(payload.Status, "declined") || strings.EqualFold(payload.Status, "failed") || strings.EqualFold(payload.Status, "voided") {
		st = "failed"
	}
	return &ParsedPaymentEvent{
		InvoiceNumber: payload.InvoiceNumber,
		Status:        st,
		Gateway:       gw,
		ExternalRef:   payload.ExternalRef,
	}, nil
}

func parseWompiWebhook(secret, checksum string, timestamp int64, props []string, data map[string]interface{}) (*ParsedPaymentEvent, error) {
	var b strings.Builder
	for _, prop := range props {
		val := lookupDotted(data, prop)
		b.WriteString(formatWompiVal(val))
	}
	b.WriteString(strconv.FormatInt(timestamp, 10))
	b.WriteString(secret)

	sum := sha256.Sum256([]byte(b.String()))
	expected := hex.EncodeToString(sum[:])
	if !hmac.Equal([]byte(strings.ToLower(checksum)), []byte(strings.ToLower(expected))) {
		return nil, ErrWebhookSignatureInvalid
	}

	txMap, ok := data["transaction"].(map[string]interface{})
	if !ok {
		return nil, ErrWebhookPayloadInvalid
	}
	ref, _ := txMap["reference"].(string)
	txStatus, _ := txMap["status"].(string)
	txID, _ := txMap["id"].(string)
	if ref == "" {
		return nil, ErrWebhookPayloadInvalid
	}
	st := "pending"
	switch strings.ToUpper(txStatus) {
	case "APPROVED":
		st = "paid"
	case "DECLINED", "ERROR", "VOIDED":
		st = "failed"
	}
	return &ParsedPaymentEvent{
		InvoiceNumber: ref,
		Status:        st,
		Gateway:       "wompi",
		ExternalRef:   txID,
	}, nil
}

func parseStripeWebhook(secret, sigHeader string, rawBody []byte) (*ParsedPaymentEvent, error) {
	if secret == "" {
		return nil, ErrWebhookSignatureMissing
	}
	var ts string
	var sigs []string
	for _, part := range strings.Split(sigHeader, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts = kv[1]
		case "v1":
			sigs = append(sigs, kv[1])
		}
	}
	if ts == "" || len(sigs) == 0 {
		return nil, ErrWebhookSignatureInvalid
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	matched := false
	for _, s := range sigs {
		if hmac.Equal([]byte(strings.ToLower(s)), []byte(strings.ToLower(expected))) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, ErrWebhookSignatureInvalid
	}

	var evt struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID                string            `json:"id"`
				ClientRefID       string            `json:"client_reference_id"`
				Number            string            `json:"number"`
				PaymentStatus     string            `json:"payment_status"`
				Metadata          map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &evt); err != nil {
		return nil, ErrWebhookPayloadInvalid
	}
	invNum := evt.Data.Object.Metadata["invoice_number"]
	if invNum == "" {
		invNum = evt.Data.Object.ClientRefID
	}
	if invNum == "" {
		invNum = evt.Data.Object.Number
	}
	if invNum == "" {
		return nil, ErrWebhookPayloadInvalid
	}
	st := "pending"
	switch evt.Type {
	case "checkout.session.completed", "invoice.paid", "payment_intent.succeeded":
		st = "paid"
	case "invoice.payment_failed", "payment_intent.payment_failed":
		st = "failed"
	}
	if evt.Data.Object.PaymentStatus == "paid" {
		st = "paid"
	}
	return &ParsedPaymentEvent{
		InvoiceNumber: invNum,
		Status:        st,
		Gateway:       "stripe",
		ExternalRef:   evt.Data.Object.ID,
	}, nil
}

func lookupDotted(root map[string]interface{}, path string) interface{} {
	parts := strings.Split(path, ".")
	var cur interface{} = root
	for _, p := range parts {
		m, ok := cur.(map[string]interface{})
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

func formatWompiVal(v interface{}) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return fmt.Sprintf("%v", t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", t)
	}
}

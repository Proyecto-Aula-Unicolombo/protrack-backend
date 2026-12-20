package storage

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/url"
	"strings"
	"testing"
	"time"

	"protrack-backend/internal/app/infrastructure/config"
)

func generateTestKeyPair(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	return priv, base64.StdEncoding.EncodeToString(pemBytes)
}

func TestCloudFrontSignerCannedPolicyAndVerify(t *testing.T) {
	priv, keyB64 := generateTestKeyPair(t)
	signer, err := NewCloudFrontSigner("https://d1wv9f7xn6x2bv.cloudfront.net", "KTESTKEYPAIR12", keyB64, 300)
	if err != nil {
		t.Fatalf("NewCloudFrontSigner: %v", err)
	}
	fixedNow := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	signer.now = func() time.Time { return fixedNow }

	rawURL := "https://d1wv9f7xn6x2bv.cloudfront.net/pod/12345_hash.jpg"
	signed, err := signer.SignURL(rawURL)
	if err != nil {
		t.Fatalf("SignURL: %v", err)
	}

	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	q := parsed.Query()
	if q.Get("Expires") != "1797768300" {
		t.Fatalf("Expires = %q, want 1797768300", q.Get("Expires"))
	}
	if q.Get("Key-Pair-Id") != "KTESTKEYPAIR12" {
		t.Fatalf("Key-Pair-Id = %q", q.Get("Key-Pair-Id"))
	}
	sigCF := q.Get("Signature")
	if sigCF == "" || strings.ContainsAny(sigCF, "+=/") {
		t.Fatalf("expected CloudFront URL-safe base64 signature, got %q", sigCF)
	}

	// Verify RSA-SHA1 signature against exact CloudFront canned policy
	stdB64 := strings.NewReplacer("-", "+", "_", "=", "~", "/").Replace(sigCF)
	sigBytes, err := base64.StdEncoding.DecodeString(stdB64)
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	policy := `{"Statement":[{"Resource":"https://d1wv9f7xn6x2bv.cloudfront.net/pod/12345_hash.jpg","Condition":{"DateLessThan":{"AWS:EpochTime":1797768300}}}]}`
	sum := sha1.Sum([]byte(policy))
	if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA1, sum[:], sigBytes); err != nil {
		t.Fatalf("signature verification failed: %v", err)
	}

	// Re-signing strips old signature params instead of duplicating them
	resigned, err := signer.SignURL(signed)
	if err != nil {
		t.Fatalf("re-sign failed: %v", err)
	}
	if strings.Count(resigned, "Signature=") != 1 || strings.Count(resigned, "Expires=") != 1 {
		t.Fatalf("expected single signature params after re-sign, got %q", resigned)
	}

	// Non-CloudFront URLs are returned untouched
	for _, other := range []string{"/uploads/pod/a.jpg", "http://localhost:9000/protrack-media/a.jpg", "https://other.example.com/a.jpg"} {
		got, err := signer.SignURL(other)
		if err != nil || got != other {
			t.Fatalf("expected untouched %q, got %q err=%v", other, got, err)
		}
	}
}

func TestCloudFrontSignerPKCS1AndValidation(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	signer, err := NewCloudFrontSigner("https://cdn.example.com", "K123", string(pemBytes), 0)
	if err != nil {
		t.Fatalf("expected PKCS1 PEM key to work: %v", err)
	}
	if signer.expiration != 5*time.Minute {
		t.Fatalf("expected default 5m expiration, got %v", signer.expiration)
	}
	if _, err := NewCloudFrontSigner("https://cdn.example.com", "", "abc", 60); err == nil {
		t.Fatal("expected error for missing key pair id")
	}
	if _, err := NewCloudFrontSigner("not-a-url", "K123", "abc", 60); err == nil {
		t.Fatal("expected error for invalid base URL")
	}
}

func TestStorageServiceCloudFrontIntegration(t *testing.T) {
	_, keyB64 := generateTestKeyPair(t)
	svc := NewStorageService(config.StorageConfig{
		Provider:                    "local",
		PublicURL:                   "https://d1wv9f7xn6x2bv.cloudfront.net",
		LocalDir:                    t.TempDir(),
		CloudFrontKeyPairID:         "KTEST123",
		CloudFrontPrivateKeyBase64:  keyB64,
		CloudFrontExpirationSeconds: 300,
	})
	if !svc.CloudFrontEnabled() {
		t.Fatal("expected CloudFrontEnabled to be true")
	}

	raw := "https://d1wv9f7xn6x2bv.cloudfront.net/pod/photo.jpg"
	signed := svc.SignURL(raw)
	if !strings.Contains(signed, "Signature=") || !strings.Contains(signed, "Key-Pair-Id=KTEST123") {
		t.Fatalf("expected signed URL, got %q", signed)
	}

	// SaveMedia strips signature params so DB never persists expiring signatures
	obj, err := svc.SaveMedia(signed, "pod")
	if err != nil {
		t.Fatalf("SaveMedia: %v", err)
	}
	if obj.URL != raw {
		t.Fatalf("expected canonical unsigned URL %q, got %q", raw, obj.URL)
	}

	// SignURLPtr preserves nil
	if svc.SignURLPtr(nil) != nil {
		t.Fatal("expected nil pointer preserved")
	}
	signedPtr := svc.SignURLPtr(&raw)
	if signedPtr == nil || !strings.Contains(*signedPtr, "Signature=") {
		t.Fatalf("expected signed pointer, got %v", signedPtr)
	}
	if raw != "https://d1wv9f7xn6x2bv.cloudfront.net/pod/photo.jpg" {
		t.Fatal("SignURLPtr must not mutate caller string")
	}
}

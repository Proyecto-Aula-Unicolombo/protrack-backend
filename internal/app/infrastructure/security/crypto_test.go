package security_test

import (
	"protrack-backend/internal/app/infrastructure/security"
	"testing"
)

func TestEncryptDecryptAESGCM(t *testing.T) {
	secret := "super-secret-jwt-key-for-testing-32bytes"
	plain := `{"smtp_pass":"s3cr3t!","api_key":"sk_live_abc"}`

	enc, err := security.EncryptAESGCM(plain, secret)
	if err != nil {
		t.Fatalf("EncryptAESGCM failed: %v", err)
	}
	if enc == plain {
		t.Fatal("ciphertext must not equal plaintext")
	}
	dec, err := security.DecryptAESGCM(enc, secret)
	if err != nil {
		t.Fatalf("DecryptAESGCM failed: %v", err)
	}
	if dec != plain {
		t.Fatalf("expected %q, got %q", plain, dec)
	}
	if _, err := security.DecryptAESGCM(enc, "wrong-secret"); err == nil {
		t.Fatal("decryption with wrong key must fail")
	}
}

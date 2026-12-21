package saas

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestEstimateBase64Bytes(t *testing.T) {
	raw := make([]byte, 128)
	for i := range raw {
		raw[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)

	if got := EstimateBase64Bytes(encoded); got != 128 {
		t.Fatalf("raw base64 expected 128 bytes, got %d", got)
	}
	if got := EstimateBase64Bytes("data:image/png;base64," + encoded); got != 128 {
		t.Fatalf("data URI base64 expected 128 bytes, got %d", got)
	}
	if got := EstimateBase64Bytes("https://cdn.example.com/pod.png"); got != 0 {
		t.Fatalf("http URL expected 0 bytes, got %d", got)
	}
	if got := EstimateBase64Bytes("/uploads/pod.png"); got != 0 {
		t.Fatalf("local upload path expected 0 bytes, got %d", got)
	}
	if got := EstimateBase64Bytes("   "); got != 0 {
		t.Fatalf("blank string expected 0 bytes, got %d", got)
	}
}

func TestRequiredPlanForFeature(t *testing.T) {
	cases := map[string]string{
		"custom_domain": "enterprise",
		"vrp_routing":   "growth",
		"omnichannel":   "growth",
		"audit_export":  "growth",
		"ecommerce":     "starter",
		"b2b_portal":    "starter",
		"unknown":       "starter",
	}
	for feat, want := range cases {
		if got := RequiredPlanForFeature(feat); got != want {
			t.Errorf("RequiredPlanForFeature(%q) = %q, want %q", feat, got, want)
		}
	}
}

func TestRequireFeatureMiddleware_SuperAdminBypassAndMissingTenant(t *testing.T) {
	qs := NewQuotaService(nil)
	app := fiber.New()

	app.Get("/superadmin-ok", func(c fiber.Ctx) error {
		c.Locals("user_role", "superadmin")
		return c.Next()
	}, qs.RequireFeature("custom_domain"), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"ok": true})
	})

	app.Get("/no-tenant", func(c fiber.Ctx) error {
		c.Locals("user_role", "admin")
		return c.Next()
	}, qs.RequireFeature("vrp_routing"), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"ok": true})
	})

	req1 := httptest.NewRequest(http.MethodGet, "/superadmin-ok", nil)
	resp1, err := app.Test(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected superadmin bypass 200, got resp=%v err=%v", resp1, err)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/no-tenant", nil)
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected missing tenant 401, got status=%d err=%v", resp2.StatusCode, err)
	}
	body, _ := io.ReadAll(resp2.Body)
	var parsed map[string]interface{}
	_ = json.Unmarshal(body, &parsed)
	if parsed["error"] != "missing_tenant" {
		t.Fatalf("expected missing_tenant error, got %s", string(body))
	}
}

func TestProviderCredentialsHelpers(t *testing.T) {
	var nilCreds *ProviderCredentials
	if nilCreds.ConfigString("a") != "" || nilCreds.SecretString("b") != "" {
		t.Fatal("nil ProviderCredentials should return empty strings")
	}
	creds := &ProviderCredentials{
		Config:  map[string]interface{}{"host": "smtp.example.com", "port": 587},
		Secrets: map[string]string{"api_key": "secret-val"},
		Active:  true,
	}
	if creds.ConfigString("host") != "smtp.example.com" {
		t.Fatalf("unexpected host: %q", creds.ConfigString("host"))
	}
	if creds.ConfigString("port") != "" {
		t.Fatalf("non-string config value should return empty string")
	}
	if creds.SecretString("api_key") != "secret-val" {
		t.Fatalf("unexpected secret: %q", creds.SecretString("api_key"))
	}
}

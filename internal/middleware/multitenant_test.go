package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestMultiTenantIsolationAndSuperAdminSwitch(t *testing.T) {
	jwtSvc := auth.NewJWTService("test-secret-super-secure-32-bytes!!")
	app := fiber.New()

	protected := app.Group("/api/v1", middleware.JWTAuth(jwtSvc))
	protected.Get("/scope", func(c fiber.Ctx) error {
		tid, isGlobal := middleware.FilterTenantID(c)
		writeTID, _ := middleware.WriteTenantID(c)
		return c.JSON(fiber.Map{
			"filter_tenant_id": tid,
			"is_global":        isGlobal,
			"write_tenant_id":  writeTID,
			"is_superadmin":    middleware.IsSuperAdmin(c),
		})
	})
	protected.Get("/tenants", middleware.RequireSuperAdmin(), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	// 1. Tenant admin (tenant 2) trying to spoof X-Tenant-ID: 1 -> 403
	admin2Token, err := jwtSvc.GenerateTokenWithContext(20, 2, "admin@acme.co", "admin", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error generating token: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scope", nil)
	req.Header.Set("Authorization", "Bearer "+admin2Token)
	req.Header.Set("X-Tenant-ID", "1")
	resp, _ := app.Test(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when tenant admin spoofs X-Tenant-ID, got %d", resp.StatusCode)
	}

	// 2. Tenant admin (tenant 2) trying ?tenant_id=1 -> 403
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/scope?tenant_id=1", nil)
	req2.Header.Set("Authorization", "Bearer "+admin2Token)
	resp, _ = app.Test(req2)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when tenant admin spoofs ?tenant_id, got %d", resp.StatusCode)
	}

	// 3. Tenant admin (tenant 2) CANNOT access /tenants (superadmin only!)
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/tenants", nil)
	req3.Header.Set("Authorization", "Bearer "+admin2Token)
	resp, _ = app.Test(req3)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for tenant admin on /tenants, got %d", resp.StatusCode)
	}

	// 4. Tenant admin (tenant 2) normal call is strictly locked to tenant 2
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/scope", nil)
	req4.Header.Set("Authorization", "Bearer "+admin2Token)
	resp, _ = app.Test(req4)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var body map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body["filter_tenant_id"].(float64) != 2 || body["is_global"].(bool) {
		t.Fatalf("expected tenant admin locked to tenant 2, got %+v", body)
	}

	// 5. Superadmin default sees ALL tenants globally (is_global=true, filter_tenant_id=0)
	superToken, _ := jwtSvc.GenerateTokenWithContext(1, 1, "admin@protrack.co", "superadmin", nil, nil)
	req5 := httptest.NewRequest(http.MethodGet, "/api/v1/scope", nil)
	req5.Header.Set("Authorization", "Bearer "+superToken)
	resp, _ = app.Test(req5)
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if !body["is_global"].(bool) || body["filter_tenant_id"].(float64) != 0 || body["write_tenant_id"].(float64) != 1 {
		t.Fatalf("expected superadmin global mode with home write_tenant_id=1, got %+v", body)
	}

	// 6. Superadmin with X-Tenant-ID: 7 switches context cleanly
	req6 := httptest.NewRequest(http.MethodGet, "/api/v1/scope", nil)
	req6.Header.Set("Authorization", "Bearer "+superToken)
	req6.Header.Set("X-Tenant-ID", "7")
	resp, _ = app.Test(req6)
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body["is_global"].(bool) || body["filter_tenant_id"].(float64) != 7 || body["write_tenant_id"].(float64) != 7 {
		t.Fatalf("expected superadmin switched to tenant 7, got %+v", body)
	}

	// 7. Superadmin CAN access /tenants
	req7 := httptest.NewRequest(http.MethodGet, "/api/v1/tenants", nil)
	req7.Header.Set("Authorization", "Bearer "+superToken)
	resp, _ = app.Test(req7)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for superadmin on /tenants, got %d", resp.StatusCode)
	}

	// 8. Token generation fails closed on tenantID == 0
	if _, err := jwtSvc.GenerateTokenWithContext(1, 0, "x@y.co", "admin", nil, nil); err == nil {
		t.Fatal("expected error generating token with tenantID=0")
	}
}

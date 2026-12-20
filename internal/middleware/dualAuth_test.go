package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestJWTAndRBACMiddleware(t *testing.T) {
	jwtSvc := auth.NewJWTService("test-secret-super-secure-32-bytes!!")
	app := fiber.New()

	protected := app.Group("/api/v1", middleware.JWTAuth(jwtSvc))
	protected.Get("/admin-only", middleware.RequireRoles("admin", "coord"), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})
	protected.Get("/driver-ok", middleware.RequireRoles("admin", "coord", "driver"), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	// 1. Unauthenticated must get 401
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admin-only", nil))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous, got %d (err=%v)", resp.StatusCode, err)
	}

	// 2. Driver token on admin-only must get 403 (RN-05)
	did := uint(7)
	driverToken, _ := jwtSvc.GenerateTokenWithContext(10, 1, "drv@protrack.co", "driver", &did, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+driverToken)
	resp, err = app.Test(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("RN-05 violation: expected 403 for driver on admin route, got %d", resp.StatusCode)
	}

	// 3. Driver token on driver-ok must get 200
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/driver-ok", nil)
	req2.Header.Set("Authorization", "Bearer "+driverToken)
	resp, err = app.Test(req2)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for driver on driver route, got %d", resp.StatusCode)
	}

	// 4. Public tracking token MUST be rejected by JWTAuth (cannot access internal API!)
	trackToken, _ := jwtSvc.GenerateTrackingToken(42, 1, "PTK-001")
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/driver-ok", nil)
	req3.Header.Set("Authorization", "Bearer "+trackToken)
	resp, err = app.Test(req3)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tracking token must not authenticate internal API, got %d", resp.StatusCode)
	}

	// 5. Superadmin passes admin routes
	superToken, _ := jwtSvc.GenerateTokenWithContext(1, 1, "sa@protrack.co", "superadmin", nil, nil)
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/admin-only", nil)
	req4.Header.Set("Authorization", "Bearer "+superToken)
	resp, err = app.Test(req4)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for superadmin, got %d", resp.StatusCode)
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	app := fiber.New()
	app.Get("/limited", middleware.RateLimit(2, time.Minute, func(c fiber.Ctx) string { return "unit-test" }), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	for i := 1; i <= 2; i++ {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/limited", nil))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i, resp.StatusCode)
		}
	}
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/limited", nil))
	if err != nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("3rd request expected 429, got %d", resp.StatusCode)
	}
}

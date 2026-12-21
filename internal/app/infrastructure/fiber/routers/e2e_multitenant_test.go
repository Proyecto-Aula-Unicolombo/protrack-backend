//go:build e2e

package routers

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"protrack-backend/internal/app/infrastructure/config"
	dbconfig "protrack-backend/internal/app/infrastructure/database/config"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.Trim(strings.TrimSpace(kv[1]), `"'`)
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func doJSON(t *testing.T, app *fiber.App, method, path string, body interface{}, headers map[string]string) (int, map[string]interface{}, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("app.Test %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	parsed := map[string]interface{}{}
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, string(raw)
}

func doRaw(t *testing.T, app *fiber.App, method, path string, rawBody []byte, headers map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("app.Test raw %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func doUpload(t *testing.T, app *fiber.App, token string, data []byte) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("folder", "e2e")
	part, _ := mw.CreateFormFile("file", "pod.bin")
	_, _ = part.Write(data)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func tableCount(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func cleanupTenant(db *sql.DB, tid uint) {
	if tid <= 1 {
		return
	}
	stmts := []string{
		`DELETE FROM informationdeliveries WHERE tenant_id = $1`,
		`DELETE FROM deliverystops WHERE tenant_id = $1`,
		`DELETE FROM tracks WHERE tenant_id = $1`,
		`DELETE FROM incidents WHERE tenant_id = $1`,
		`DELETE FROM packages WHERE tenant_id = $1`,
		`DELETE FROM comercialinformations WHERE tenant_id = $1`,
		`DELETE FROM addresspackages WHERE tenant_id = $1`,
		`DELETE FROM orders WHERE tenant_id = $1`,
		`DELETE FROM payment_transactions WHERE tenant_id = $1`,
		`DELETE FROM invoices WHERE tenant_id = $1`,
		`DELETE FROM ecommerce_integrations WHERE tenant_id = $1`,
		`DELETE FROM receivers WHERE tenant_id = $1`,
		`DELETE FROM senders WHERE tenant_id = $1`,
		`DELETE FROM vehicles WHERE tenant_id = $1`,
		`DELETE FROM drivers WHERE tenant_id = $1`,
		`DELETE FROM audit_logs WHERE tenant_id = $1`,
		`DELETE FROM notification_logs WHERE tenant_id = $1`,
		`DELETE FROM idempotency_keys WHERE tenant_id = $1`,
		`DELETE FROM refresh_tokens WHERE tenant_id = $1`,
		`DELETE FROM password_resets WHERE tenant_id = $1`,
		`DELETE FROM tenant_invitations WHERE tenant_id = $1`,
		`DELETE FROM tenant_integrations WHERE tenant_id = $1`,
		`DELETE FROM tenant_subscriptions WHERE tenant_id = $1`,
		`DELETE FROM saas_invoices WHERE tenant_id = $1`,
		`DELETE FROM tenant_storage_usage WHERE tenant_id = $1`,
		`DELETE FROM users WHERE tenant_id = $1`,
		`DELETE FROM tenants WHERE id = $1`,
	}
	for _, q := range stmts {
		_, _ = db.Exec(q, tid)
	}
}

func TestE2E_MultiTenantAndSubscriptions(t *testing.T) {
	repoRoot, _ := filepath.Abs("../../../../..")
	loadDotEnv(filepath.Join(repoRoot, ".env"))
	if os.Getenv("DB_HOST") == "" {
		t.Fatalf(".env not loaded from %s (DB_HOST empty)", filepath.Join(repoRoot, ".env"))
	}

	db, err := dbconfig.SetDB()
	if err != nil {
		t.Fatalf("connect supabase: %v", err)
	}
	defer db.Close()

	// Snapshot initial counts
	trackedTables := []string{
		"tenants", "users", "drivers", "senders", "packages",
		"tenant_subscriptions", "saas_invoices", "tenant_integrations",
		"ecommerce_integrations", "notification_logs",
	}
	initialCounts := make(map[string]int, len(trackedTables))
	for _, tbl := range trackedTables {
		initialCounts[tbl] = tableCount(t, db, tbl)
	}

	tmpDir := t.TempDir()
	storageSvc := storage.NewStorageService(config.StorageConfig{
		Provider: "local",
		LocalDir: tmpDir,
	})

	cfg := &config.Config{
		AppEnv:        "test",
		JWTSecret:     "e2e-jwt-secret-key-32-bytes-minimum!",
		PublicBaseURL: "http://localhost:3000",
		Payments: config.PaymentsConfig{
			WompiWebhookSecret:  "e2e-wompi-events-secret",
			StripeWebhookSecret: "whsec_e2e_stripe_secret",
			WebhookSecret:       "e2e-custom-hmac-secret",
			WompiBaseURL:        "https://sandbox.wompi.co/p",
		},
	}

	app := fiber.New()
	SetupRouters(app, RouterDeps{
		DB:         db,
		Cfg:        cfg,
		StorageSvc: storageSvc,
		// EmailSender nil so no real emails leave during E2E
	})

	jwtSvc := auth.NewJWTService(cfg.JWTSecret)
	saToken, err := jwtSvc.GenerateTokenWithContext(1, 1, "estudiandovazmore@gmail.com", "superadmin", nil, nil)
	if err != nil {
		t.Fatalf("generate superadmin token: %v", err)
	}

	stamp := time.Now().UnixNano()
	slugA := fmt.Sprintf("e2e-sub-a-%d", stamp%1000000)
	slugB := fmt.Sprintf("e2e-sub-b-%d", stamp%1000000)
	emailA := fmt.Sprintf("admin-a-%d@e2e.invalid", stamp%1000000)
	emailB := fmt.Sprintf("admin-b-%d@e2e.invalid", stamp%1000000)

	var tenantAID, tenantBID uint
	defer func() {
		// Cleanup strictly disposable tenants & assert initial Supabase state restored
		cleanupTenant(db, tenantAID)
		cleanupTenant(db, tenantBID)
		middleware.InvalidateTenantAuthCache(tenantAID)
		middleware.InvalidateTenantAuthCache(tenantBID)
		for _, tbl := range trackedTables {
			got := tableCount(t, db, tbl)
			if got != initialCounts[tbl] {
				t.Errorf("cleanup mismatch on %s: got %d, want %d", tbl, got, initialCounts[tbl])
			}
		}
		var rootActive bool
		if err := db.QueryRow(`SELECT is_active FROM tenants WHERE id = 1`).Scan(&rootActive); err != nil || !rootActive {
			t.Errorf("root tenant #1 altered! active=%v err=%v", rootActive, err)
		}
	}()

	// 1. Public plans
	st, body, raw := doJSON(t, app, http.MethodGet, "/api/v1/public/plans", nil, nil)
	if st != 200 {
		t.Fatalf("GET /public/plans status=%d raw=%s", st, raw)
	}
	plansSlice, _ := body["data"].([]interface{})
	if len(plansSlice) < 3 {
		t.Fatalf("expected >=3 public plans, got %d (%s)", len(plansSlice), raw)
	}

	// 2. Onboarding Tenant A (starter) & Tenant B (growth)
	st, regA, raw := doJSON(t, app, http.MethodPost, "/api/v1/onboarding/register", map[string]interface{}{
		"company_name":   "E2E Starter A",
		"slug":           slugA,
		"plan":           "starter",
		"admin_name":     "Ana",
		"admin_email":    emailA,
		"admin_password": "Password123!",
	}, nil)
	if st != 201 {
		t.Fatalf("register A failed: %d %s", st, raw)
	}
	tenantAID = uint(regA["tenant_id"].(float64))

	st, regB, raw := doJSON(t, app, http.MethodPost, "/api/v1/onboarding/register", map[string]interface{}{
		"company_name":   "E2E Growth B",
		"slug":           slugB,
		"plan":           "growth",
		"admin_name":     "Beto",
		"admin_email":    emailB,
		"admin_password": "Password123!",
	}, nil)
	if st != 201 {
		t.Fatalf("register B failed: %d %s", st, raw)
	}
	tenantBID = uint(regB["tenant_id"].(float64))

	// Public branding check
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/public/branding/"+slugA, nil, nil)
	if st != 200 {
		t.Fatalf("branding A failed: %d %s", st, raw)
	}

	// 3. Login + /auth/me check
	st, loginA, raw := doJSON(t, app, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": emailA, "password": "Password123!",
	}, nil)
	if st != 200 {
		t.Fatalf("login A failed: %d %s", st, raw)
	}
	tokA := loginA["token"].(string)

	st, loginB, raw := doJSON(t, app, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": emailB, "password": "Password123!",
	}, nil)
	if st != 200 {
		t.Fatalf("login B failed: %d %s", st, raw)
	}
	tokB := loginB["token"].(string)

	st, meA, raw := doJSON(t, app, http.MethodGet, "/api/v1/auth/me", nil, map[string]string{"Authorization": "Bearer " + tokA})
	if st != 200 {
		t.Fatalf("/auth/me A failed: %d %s", st, raw)
	}
	tenantObj, _ := meA["tenant"].(map[string]interface{})
	if tenantObj["subscription_status"] != "trialing" || tenantObj["trial_ends_at"] == "" {
		t.Fatalf("expected trialing status & trial_ends_at in /auth/me, got %s", raw)
	}

	hdrA := map[string]string{"Authorization": "Bearer " + tokA}
	hdrB := map[string]string{"Authorization": "Bearer " + tokB}
	hdrSA := map[string]string{"Authorization": "Bearer " + saToken}

	// 4. Feature flags on Starter (A) vs Growth (B) vs SuperAdmin
	st, errBody, raw := doJSON(t, app, http.MethodPost, "/api/v1/routing/optimize", map[string]interface{}{"order_ids": []int{}}, hdrA)
	if st != 403 || errBody["error"] != "feature_disabled" || errBody["required_plan"] != "growth" {
		t.Fatalf("A vrp_routing expected 403 feature_disabled/growth, got %d %s", st, raw)
	}
	st, errBody, _ = doJSON(t, app, http.MethodPost, "/api/v1/routing/optimize", map[string]interface{}{"order_ids": []int{}}, hdrB)
	if st == 403 && errBody["error"] == "feature_disabled" {
		t.Fatalf("B (growth) should NOT be blocked on vrp_routing")
	}
	st, errBody, _ = doJSON(t, app, http.MethodPost, "/api/v1/routing/optimize", map[string]interface{}{"order_ids": []int{}}, hdrSA)
	if st == 403 && errBody["error"] == "feature_disabled" {
		t.Fatalf("superadmin should bypass vrp_routing feature flag")
	}

	st, errBody, raw = doJSON(t, app, http.MethodPost, "/api/v1/notifications/send", map[string]string{
		"channel": "whatsapp", "recipient": "+573001112233", "body": "hola",
	}, hdrA)
	if st != 403 || errBody["error"] != "feature_disabled" {
		t.Fatalf("A whatsapp expected 403 feature_disabled, got %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/api/v1/notifications/send", map[string]string{
		"channel": "email", "recipient": "test@e2e.invalid", "subject": "E2E", "body": "hola",
	}, hdrA)
	if st != 200 && st != 201 {
		t.Fatalf("A transactional email should be allowed without omnichannel, got %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/api/v1/notifications/send", map[string]string{
		"channel": "whatsapp", "recipient": "+573001112233", "body": "hola",
	}, hdrB)
	if st != 200 && st != 201 {
		t.Fatalf("B (growth) whatsapp should be allowed, got %d %s", st, raw)
	}

	st, errBody, raw = doJSON(t, app, http.MethodGet, "/api/v1/reports/export?format=csv", nil, hdrA)
	if st != 403 || errBody["error"] != "feature_disabled" {
		t.Fatalf("A reports/export expected 403 feature_disabled, got %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/audit-logs", nil, hdrA)
	if st != 403 {
		t.Fatalf("A audit-logs expected 403 feature_disabled, got %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/audit-logs", nil, hdrB)
	if st != 200 {
		t.Fatalf("B audit-logs expected 200, got %d %s", st, raw)
	}
	st, errBody, raw = doJSON(t, app, http.MethodPut, "/api/v1/tenant/settings", map[string]string{"custom_domain": "logistica-a.example.com"}, hdrA)
	if st != 403 || errBody["error"] != "feature_disabled" || errBody["required_plan"] != "enterprise" {
		t.Fatalf("A custom_domain expected 403 enterprise, got %d %s", st, raw)
	}
	st, errBody, raw = doJSON(t, app, http.MethodPut, "/api/v1/tenant/settings", map[string]string{"custom_domain": "logistica-b.example.com"}, hdrB)
	if st != 403 || errBody["error"] != "feature_disabled" {
		t.Fatalf("B custom_domain expected 403 enterprise, got %d %s", st, raw)
	}

	// 5. Cross-tenant isolation & SuperAdmin global + switch
	st, drvA, raw := doJSON(t, app, http.MethodPost, "/api/v1/drivers", map[string]string{
		"name": "Carlos", "last_name": "A", "email": fmt.Sprintf("drv-a-%d@e2e.invalid", stamp%1000000),
		"password": "Password123!", "phone_number": "3001110001", "num_licence": fmt.Sprintf("LIC-A-%d", stamp%1000000),
	}, hdrA)
	if st != 201 {
		t.Fatalf("create driver A failed: %d %s", st, raw)
	}
	_ = drvA

	st, sndA, raw := doJSON(t, app, http.MethodPost, "/external/senders/register", map[string]string{
		"tenant_slug": slugA, "name": "Sender A", "document": fmt.Sprintf("900%d", stamp%100000),
		"address": "Calle 1", "phone_number": "3001111111", "email": fmt.Sprintf("snd-a-%d@e2e.invalid", stamp%1000000),
	}, nil)
	if st != 201 {
		t.Fatalf("register sender A failed: %d %s", st, raw)
	}
	apiKeyA := sndA["api_key"].(string)
	senderAID := uint(sndA["sender_id"].(float64))

	st, sndB, raw := doJSON(t, app, http.MethodPost, "/external/senders/register", map[string]string{
		"tenant_slug": slugB, "name": "Sender B", "document": fmt.Sprintf("901%d", stamp%100000),
		"address": "Calle 2", "phone_number": "3002222222", "email": fmt.Sprintf("snd-b-%d@e2e.invalid", stamp%1000000),
	}, nil)
	if st != 201 {
		t.Fatalf("register sender B failed: %d %s", st, raw)
	}
	_ = sndB

	// Spoofing X-Tenant-ID by non-superadmin -> 403 cross_tenant_denied
	st, errBody, raw = doJSON(t, app, http.MethodGet, "/api/v1/senders", nil, map[string]string{
		"Authorization": "Bearer " + tokA, "X-Tenant-ID": fmt.Sprintf("%d", tenantBID),
	})
	if st != 403 || errBody["error"] != "cross_tenant_denied" {
		t.Fatalf("expected 403 cross_tenant_denied, got %d %s", st, raw)
	}

	// Non-superadmin blocked on /api/v1/tenants
	st, errBody, raw = doJSON(t, app, http.MethodGet, "/api/v1/tenants", nil, hdrA)
	if st != 403 {
		t.Fatalf("expected 403 on /tenants for tenant admin, got %d %s", st, raw)
	}

	// A sees only Sender A
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/senders", nil, hdrA)
	if st != 200 || !strings.Contains(raw, "Sender A") || strings.Contains(raw, "Sender B") {
		t.Fatalf("A senders isolation failed: %d %s", st, raw)
	}

	// SuperAdmin sees both globally and filters via X-Tenant-ID
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/senders", nil, hdrSA)
	if st != 200 || !strings.Contains(raw, "Sender A") || !strings.Contains(raw, "Sender B") {
		t.Fatalf("superadmin global senders failed: %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodGet, "/api/v1/senders", nil, map[string]string{
		"Authorization": "Bearer " + saToken, "X-Tenant-ID": fmt.Sprintf("%d", tenantBID),
	})
	if st != 200 || strings.Contains(raw, "Sender A") || !strings.Contains(raw, "Sender B") {
		t.Fatalf("superadmin X-Tenant-ID switch failed: %d %s", st, raw)
	}

	// 6. Hard Quotas: drivers (402), monthly packages (402), storage (402)
	_, _ = db.Exec(`UPDATE tenants SET max_drivers = 1, monthly_package_limit = 1, storage_limit_mb = 1 WHERE id = $1`, tenantAID)
	_, _ = db.Exec(`UPDATE tenant_storage_usage SET used_bytes = 1048500 WHERE tenant_id = $1`, tenantAID)

	st, errBody, raw = doJSON(t, app, http.MethodPost, "/api/v1/drivers", map[string]string{
		"name": "Extra", "last_name": "Drv", "email": fmt.Sprintf("drv-a2-%d@e2e.invalid", stamp%1000000),
		"password": "Password123!", "phone_number": "3001110002", "num_licence": fmt.Sprintf("LIC-A2-%d", stamp%1000000),
	}, hdrA)
	if st != 402 || errBody["error"] != "quota_exceeded" {
		t.Fatalf("expected 402 driver quota_exceeded, got %d %s", st, raw)
	}

	pkgPayload := func(num string) []map[string]interface{} {
		return []map[string]interface{}{{
			"numpackage":         num,
			"descriptioncontent": "Caja E2E",
			"weight":             1.5,
			"dimension":          "10x10x10",
			"declaredvalue":      50000,
			"typepackage":        "paquete",
			"is_fragile":         false,
			"addresspackage":     map[string]interface{}{"origin": "Bodega Central", "destination": "Cra 1 #2-3", "lat": 10.39, "lng": -75.47},
			"comercialinformation": map[string]interface{}{
				"cost_sending": 10000, "is_paid": false,
			},
			"receiver": map[string]interface{}{
				"name": "Rec", "last_name": "E2E", "document": fmt.Sprintf("800%d", stamp%100000),
				"address": "Cra 1", "phone_number": "3009999999", "email": fmt.Sprintf("rec-%s@e2e.invalid", num),
			},
		}}
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/external/api/v1/packages", pkgPayload(fmt.Sprintf("E2E-1-%d", stamp%1000000)), map[string]string{"X-API-Key": apiKeyA})
	if st != 201 && st != 200 {
		t.Fatalf("1st external package failed: %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/external/api/v1/packages", pkgPayload(fmt.Sprintf("E2E-2-%d", stamp%1000000)), map[string]string{"X-API-Key": apiKeyA})
	if st != 402 {
		t.Fatalf("2nd external package expected 402 quota_exceeded, got %d %s", st, raw)
	}

	st, rawUp := doUpload(t, app, tokA, bytes.Repeat([]byte("X"), 300))
	if st != 402 || !strings.Contains(rawUp, "storage_quota_exceeded") {
		t.Fatalf("upload expected 402 storage_quota_exceeded, got %d %s", st, rawUp)
	}

	// 7. Encrypted per-tenant integration (AES-256-GCM)
	const secretVal = "prv_integrity_super_secret_e2e"
	st, _, raw = doJSON(t, app, http.MethodPut, "/api/v1/tenant/integrations", map[string]interface{}{
		"provider": "wompi",
		"config":   map[string]string{"public_key": "pub_test_e2e"},
		"secrets":  map[string]string{"integrity_secret": secretVal},
	}, hdrA)
	if st != 200 {
		t.Fatalf("save integration failed: %d %s", st, raw)
	}
	var dbCipher string
	_ = db.QueryRow(`SELECT secrets_encrypted FROM tenant_integrations WHERE tenant_id = $1 AND provider = 'wompi'`, tenantAID).Scan(&dbCipher)
	if dbCipher == "" || strings.Contains(dbCipher, secretVal) {
		t.Fatalf("expected encrypted secret in DB without plaintext")
	}
	creds, ok, err := saas.LoadProviderConfig(t.Context(), db, cfg.JWTSecret, tenantAID, "wompi")
	if err != nil || !ok || creds.SecretString("integrity_secret") != secretVal {
		t.Fatalf("LoadProviderConfig decrypt mismatch: ok=%v err=%v val=%q", ok, err, creds.SecretString("integrity_secret"))
	}

	// 8. E-commerce webhook feature flag enforcement
	_, _ = db.Exec(`INSERT INTO ecommerce_integrations (tenant_id, sender_id, platform, store_url, webhook_secret) VALUES ($1, $2, 'shopify', 'https://e2e.myshopify.com', 'wh_e2e')`, tenantAID, senderAID)
	_, _ = db.Exec(`UPDATE tenants SET features = '{"ecommerce":false,"vrp_routing":false,"omnichannel":false,"b2b_portal":true,"custom_domain":false,"audit_export":false}'::jsonb WHERE id = $1`, tenantAID)
	st, rawEcom := doRaw(t, app, http.MethodPost, fmt.Sprintf("/external/webhooks/ecommerce/shopify/%d", senderAID), []byte(`{}`), nil)
	if st != 403 || !strings.Contains(rawEcom, "feature_disabled") {
		t.Fatalf("ecommerce webhook with flag=false expected 403 feature_disabled, got %d %s", st, rawEcom)
	}

	// 9. Subscription upgrade via Wompi native, Stripe native, and Custom HMAC webhooks
	st, cp1, raw := doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/change-plan", map[string]string{
		"plan_code": "growth", "billing_cycle": "annual",
	}, hdrA)
	if st != 201 {
		t.Fatalf("change-plan growth failed: %d %s", st, raw)
	}
	inv1 := cp1["invoice_number"].(string)

	// Invalid webhook signature -> 401
	st, raw = doRaw(t, app, http.MethodPost, "/external/webhooks/payments", []byte(`{"invoice_number":"`+inv1+`","status":"paid"}`), map[string]string{"X-Payment-Signature": "bad"})
	if st != 401 {
		t.Fatalf("invalid webhook expected 401, got %d %s", st, raw)
	}

	// Valid Wompi native webhook activates Growth!
	ts := time.Now().Unix()
	props := []string{"transaction.id", "transaction.status", "transaction.amount_in_cents"}
	wData := map[string]interface{}{
		"transaction": map[string]interface{}{
			"id": "wmp-e2e-1", "status": "APPROVED", "reference": inv1, "amount_in_cents": float64(499000000),
		},
	}
	wSum := sha256.Sum256([]byte(fmt.Sprintf("wmp-e2e-1APPROVED499000000%d%s", ts, cfg.Payments.WompiWebhookSecret)))
	wBody, _ := json.Marshal(map[string]interface{}{
		"event": "transaction.updated", "timestamp": ts, "data": wData,
		"signature": map[string]interface{}{"properties": props, "checksum": hex.EncodeToString(wSum[:])},
	})
	st, raw = doRaw(t, app, http.MethodPost, "/external/webhooks/payments", wBody, nil)
	if st != 200 {
		t.Fatalf("wompi native webhook failed: %d %s", st, raw)
	}
	// Now vrp_routing MUST be unlocked for A!
	st, errBody, _ = doJSON(t, app, http.MethodPost, "/api/v1/routing/optimize", map[string]interface{}{"order_ids": []int{}}, hdrA)
	if st == 403 && errBody["error"] == "feature_disabled" {
		t.Fatalf("A upgraded to growth via Wompi webhook should unlock vrp_routing!")
	}

	// Stripe native webhook upgrades A to Enterprise!
	st, cp2, raw := doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/change-plan", map[string]string{
		"plan_code": "enterprise", "billing_cycle": "monthly",
	}, hdrA)
	if st != 201 {
		t.Fatalf("change-plan enterprise failed: %d %s", st, raw)
	}
	inv2 := cp2["invoice_number"].(string)
	sBody, _ := json.Marshal(map[string]interface{}{
		"type": "checkout.session.completed",
		"data": map[string]interface{}{
			"object": map[string]interface{}{
				"id": "cs_e2e_2", "payment_status": "paid",
				"metadata": map[string]string{"invoice_number": inv2},
			},
		},
	})
	sTs := fmt.Sprintf("%d", time.Now().Unix())
	sMac := hmac.New(sha256.New, []byte(cfg.Payments.StripeWebhookSecret))
	sMac.Write([]byte(sTs + "."))
	sMac.Write(sBody)
	sSig := fmt.Sprintf("t=%s,v1=%s", sTs, hex.EncodeToString(sMac.Sum(nil)))
	st, raw = doRaw(t, app, http.MethodPost, "/external/webhooks/payments", sBody, map[string]string{"Stripe-Signature": sSig})
	if st != 200 {
		t.Fatalf("stripe native webhook failed: %d %s", st, raw)
	}
	// Enterprise unlocks custom_domain!
	st, _, raw = doJSON(t, app, http.MethodPut, "/api/v1/tenant/settings", map[string]string{"custom_domain": fmt.Sprintf("%s.e2e.local", slugA)}, hdrA)
	if st != 200 {
		t.Fatalf("A upgraded to enterprise should unlock custom_domain, got %d %s", st, raw)
	}

	// Custom HMAC webhook activates 3rd invoice (growth)
	st, cp3, raw := doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/change-plan", map[string]string{
		"plan_code": "growth", "billing_cycle": "monthly",
	}, hdrA)
	if st != 201 {
		t.Fatalf("change-plan 3 failed: %d %s", st, raw)
	}
	inv3 := cp3["invoice_number"].(string)
	cBody := []byte(fmt.Sprintf(`{"invoice_number":"%s","status":"paid","gateway":"custom","external_ref":"cust-e2e-3"}`, inv3))
	cMac := hmac.New(sha256.New, []byte(cfg.Payments.WebhookSecret))
	cMac.Write(cBody)
	st, raw = doRaw(t, app, http.MethodPost, "/external/webhooks/payments", cBody, map[string]string{"X-Payment-Signature": hex.EncodeToString(cMac.Sum(nil))})
	if st != 200 {
		t.Fatalf("custom HMAC webhook failed: %d %s", st, raw)
	}

	// 10. SuperAdmin UpdateTenant auto-syncs plan limits/features
	st, _, raw = doJSON(t, app, http.MethodPatch, fmt.Sprintf("/api/v1/tenants/%d", tenantBID), map[string]string{"plan": "enterprise"}, hdrSA)
	if st != 200 {
		t.Fatalf("superadmin PATCH tenant plan failed: %d %s", st, raw)
	}
	var bDrivers int
	_ = db.QueryRow(`SELECT max_drivers FROM tenants WHERE id = $1`, tenantBID).Scan(&bDrivers)
	if bDrivers != 500 {
		t.Fatalf("expected enterprise max_drivers=500 after superadmin plan sync, got %d", bDrivers)
	}

	// 11. Cancel / Reactivate + SubscriptionWorker.ProcessOnce
	st, _, raw = doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/cancel", nil, hdrA)
	if st != 200 {
		t.Fatalf("cancel A failed: %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/reactivate", nil, hdrA)
	if st != 200 {
		t.Fatalf("reactivate A failed: %d %s", st, raw)
	}
	st, _, raw = doJSON(t, app, http.MethodPost, "/api/v1/tenant/subscription/cancel", nil, hdrA)
	if st != 200 {
		t.Fatalf("cancel A again failed: %d %s", st, raw)
	}

	worker := saas.NewSubscriptionWorker(db, nil)
	// A active + cancel_at_period_end expired -> canceled + suspended
	_, _ = db.Exec(`UPDATE tenant_subscriptions SET current_period_end = CURRENT_TIMESTAMP - INTERVAL '1 hour' WHERE tenant_id = $1`, tenantAID)
	// B trialing expired -> past_due (still active during 3d grace)
	_, _ = db.Exec(`UPDATE tenant_subscriptions SET status = 'trialing', cancel_at_period_end = false, current_period_end = CURRENT_TIMESTAMP - INTERVAL '1 hour' WHERE tenant_id = $1`, tenantBID)

	res1, err := worker.ProcessOnce(t.Context())
	if err != nil {
		t.Fatalf("worker sweep 1 failed: %v", err)
	}
	if res1.CanceledCount < 1 || res1.TrialsMovedToPastDue < 1 {
		t.Fatalf("unexpected sweep 1 result: %+v", res1)
	}

	// A's JWT must now be rejected with 403 tenant_suspended
	st, errBody, raw = doJSON(t, app, http.MethodGet, "/api/v1/drivers", nil, hdrA)
	if st != 403 {
		t.Fatalf("canceled/suspended A expected 403, got %d %s", st, raw)
	}

	// B past 3-day grace -> suspended
	_, _ = db.Exec(`UPDATE tenant_subscriptions SET current_period_end = CURRENT_TIMESTAMP - INTERVAL '96 hours' WHERE tenant_id = $1`, tenantBID)
	res2, err := worker.ProcessOnce(t.Context())
	if err != nil {
		t.Fatalf("worker sweep 2 failed: %v", err)
	}
	if res2.SuspendedCount < 1 {
		t.Fatalf("unexpected sweep 2 result: %+v", res2)
	}
	var bActive bool
	_ = db.QueryRow(`SELECT is_active FROM tenants WHERE id = $1`, tenantBID).Scan(&bActive)
	if bActive {
		t.Fatalf("expected tenant B inactive after grace period expired")
	}
}

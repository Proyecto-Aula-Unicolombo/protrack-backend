package middleware

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"protrack-backend/internal/app/domain/tenantctx"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/externalServices/services"

	"github.com/gofiber/fiber/v3"
)

type authStatusEntry struct {
	userActive   bool
	tenantActive bool
	role         string
	tenantID     uint
	expiresAt    time.Time
}

type tenantRateCfgEntry struct {
	limit     int
	isActive  bool
	expiresAt time.Time
}

var (
	authCacheMu sync.RWMutex
	authCache   = make(map[uint]authStatusEntry)

	tenantRateMu    sync.RWMutex
	tenantRateCache = make(map[uint]tenantRateCfgEntry)
)

// InvalidateUserAuthCache immediately drops cached active/role status for a user.
func InvalidateUserAuthCache(userID uint) {
	authCacheMu.Lock()
	delete(authCache, userID)
	authCacheMu.Unlock()
}

// InvalidateTenantAuthCache drops cached status & rate-limit entries for a tenant.
func InvalidateTenantAuthCache(tenantID uint) {
	authCacheMu.Lock()
	for uid, e := range authCache {
		if e.tenantID == tenantID {
			delete(authCache, uid)
		}
	}
	authCacheMu.Unlock()

	tenantRateMu.Lock()
	delete(tenantRateCache, tenantID)
	tenantRateMu.Unlock()
}

func checkActiveUserAndTenant(db *sql.DB, userID, claimedTenantID uint) (userActive, tenantActive bool, dbRole string, dbTenantID uint, err error) {
	now := time.Now()
	authCacheMu.RLock()
	cached, ok := authCache[userID]
	authCacheMu.RUnlock()
	if ok && now.Before(cached.expiresAt) {
		return cached.userActive, cached.tenantActive, cached.role, cached.tenantID, nil
	}

	err = db.QueryRow(`
		SELECT COALESCE(u.is_active, false), COALESCE(t.is_active, false), u.role, u.tenant_id
		FROM users u
		JOIN tenants t ON t.id = u.tenant_id
		WHERE u.id = $1
	`, userID).Scan(&userActive, &tenantActive, &dbRole, &dbTenantID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, "", claimedTenantID, nil
		}
		return false, false, "", claimedTenantID, err
	}

	authCacheMu.Lock()
	authCache[userID] = authStatusEntry{
		userActive:   userActive,
		tenantActive: tenantActive,
		role:         dbRole,
		tenantID:     dbTenantID,
		expiresAt:    now.Add(10 * time.Second),
	}
	authCacheMu.Unlock()
	return userActive, tenantActive, dbRole, dbTenantID, nil
}

// JWTAuth validates internal access tokens without DB revocation check (kept for unit tests).
func JWTAuth(jwtService *auth.JWTService) fiber.Handler {
	return JWTAuthWithDB(jwtService, nil)
}

// JWTAuthWithDB validates internal access tokens, verifies active user & tenant in DB,
// enforces fail-closed tenant isolation, and allows superadmin context switching via X-Tenant-ID.
func JWTAuthWithDB(jwtService *auth.JWTService, db *sql.DB) fiber.Handler {
	return func(c fiber.Ctx) error {
		token := extractJWTToken(c)
		if token == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "unauthorized",
				"message": "JWT token required",
			})
		}

		claims, err := jwtService.ValidateToken(token)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_token",
				"message": "Invalid or expired JWT token",
			})
		}

		if claims.TokenType != "" && claims.TokenType != auth.TokenTypeAccess {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_token_type",
				"message": "Access token required",
			})
		}

		if claims.TenantID == 0 {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "missing_tenant",
				"message": "Token sin contexto de empresa válido",
			})
		}

		if db != nil && claims.LoginSession != "" {
			var live bool
			if err := db.QueryRowContext(c.Context(), "SELECT EXISTS(SELECT 1 FROM refresh_tokens WHERE login_session_id=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at>now())", claims.LoginSession, claims.UserID).Scan(&live); err != nil {
				return c.SendStatus(503)
			}
			if !live {
				return c.SendStatus(401)
			}
		}
		c.Locals("login_session", claims.LoginSession)
		role := strings.ToLower(claims.Role)
		tenantID := claims.TenantID

		if db != nil && claims.UserID > 0 {
			userActive, tenantActive, dbRole, dbTenantID, err := checkActiveUserAndTenant(db, claims.UserID, tenantID)
			if err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
					"error":   "auth_check_failed",
					"message": "No se pudo verificar el estado de la sesión",
				})
			}
			if !userActive {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error":   "account_inactive",
					"message": "Tu cuenta está desactivada",
				})
			}
			role = strings.ToLower(dbRole)
			tenantID = dbTenantID
			if !tenantActive && role != "superadmin" {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error":   "tenant_suspended",
					"message": "La cuenta de tu empresa se encuentra suspendida. Contacta a soporte.",
				})
			}
		}

		isSuper := role == "superadmin"
		var filterTenantID uint

		headerTID := strings.TrimSpace(c.Get("X-Tenant-ID"))
		if headerTID != "" && !strings.EqualFold(headerTID, "all") {
			parsed, err := strconv.ParseUint(headerTID, 10, 32)
			if err != nil || parsed == 0 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
					"error":   "invalid_tenant_header",
					"message": "X-Tenant-ID inválido",
				})
			}
			if isSuper {
				filterTenantID = uint(parsed)
			} else if uint(parsed) != tenantID {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error":   "cross_tenant_denied",
					"message": "No tienes permisos para acceder a datos de otra empresa",
				})
			}
		} else if !isSuper {
			filterTenantID = tenantID
		}

		// Optional ?tenant_id= override only for superadmin; non-superadmin mismatch rejected
		if qTID := strings.TrimSpace(c.Query("tenant_id")); qTID != "" && !strings.EqualFold(qTID, "all") {
			if parsed, err := strconv.ParseUint(qTID, 10, 32); err == nil && parsed > 0 {
				if isSuper {
					filterTenantID = uint(parsed)
				} else if uint(parsed) != tenantID {
					return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
						"error":   "cross_tenant_denied",
						"message": "No tienes permisos para acceder a datos de otra empresa",
					})
				}
			}
		}

		scope := tenantctx.Scope{
			TenantID:       tenantID,
			FilterTenantID: filterTenantID,
			IsSuperAdmin:   isSuper,
			UserID:         claims.UserID,
			Role:           role,
			DriverID:       claims.DriverID,
			SenderID:       claims.SenderID,
		}

		c.Locals("user_id", claims.UserID)
		c.Locals("tenant_id", tenantID)
		c.Locals("user_email", claims.Email)
		c.Locals("user_role", role)
		c.Locals("driver_id", claims.DriverID)
		c.Locals("sender_id", claims.SenderID)
		c.Locals("tenant_scope", scope)
		c.Locals("is_superadmin", isSuper)

		return c.Next()
	}
}

// RequireRoles enforces strict RBAC (RN-05). superadmin is allowed wherever admin is allowed.
func RequireRoles(allowed ...string) fiber.Handler {
	roleSet := make(map[string]struct{}, len(allowed)+1)
	for _, r := range allowed {
		roleSet[strings.ToLower(r)] = struct{}{}
	}
	if _, hasAdmin := roleSet["admin"]; hasAdmin {
		roleSet["superadmin"] = struct{}{}
	}

	return func(c fiber.Ctx) error {
		role, _ := c.Locals("user_role").(string)
		if _, ok := roleSet[strings.ToLower(role)]; !ok {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "forbidden",
				"message": "No tienes permisos para acceder a este recurso",
			})
		}
		return c.Next()
	}
}

// RequireSuperAdmin strictly restricts platform-level endpoints to the SaaS owner (superadmin).
func RequireSuperAdmin() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, _ := c.Locals("user_role").(string)
		if !strings.EqualFold(role, "superadmin") {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "superadmin_required",
				"message": "Solo el administrador de la plataforma (superadmin) puede realizar esta acción",
			})
		}
		return c.Next()
	}
}

// APIKeyAuth validates B2B X-API-Key header and rejects suspended tenants.
func APIKeyAuth(apiKeyService *services.APIKeyService) fiber.Handler {
	return func(c fiber.Ctx) error {
		apiKey := extractAPIKey(c)
		if apiKey == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "unauthorized",
				"message": "API Key required in X-API-Key header",
			})
		}

		sender, err := apiKeyService.ValidateAPIKey(apiKey)
		if err != nil {
			if errors.Is(err, services.ErrTenantSuspended) {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error":   "tenant_suspended",
					"message": "La cuenta de esta empresa operadora se encuentra suspendida",
				})
			}
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_api_key",
				"message": "Invalid or inactive API key",
			})
		}
		if sender.TenantID == 0 {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "missing_tenant",
				"message": "API key sin empresa asociada",
			})
		}

		sid := sender.ID
		scope := tenantctx.Scope{
			TenantID:       sender.TenantID,
			FilterTenantID: sender.TenantID,
			IsSuperAdmin:   false,
			Role:           "sender",
			SenderID:       &sid,
		}

		c.Locals("sender_id", sender.ID)
		c.Locals("tenant_id", sender.TenantID)
		c.Locals("sender_document", sender.Document)
		c.Locals("sender_name", sender.Name)
		c.Locals("tenant_scope", scope)
		c.Locals("is_superadmin", false)

		return c.Next()
	}
}

// SecurityHeaders adds hardened OWASP HTTP response headers.
func SecurityHeaders() fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "DENY")
		c.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Set("Permissions-Policy", "geolocation=(self), camera=(self)")
		return c.Next()
	}
}

type rateEntry struct {
	count   int
	resetAt time.Time
}

// RateLimit provides an in-memory per-key fixed-window rate limiter (RN-16).
func RateLimit(maxRequests int, window time.Duration, keyFn func(fiber.Ctx) string) fiber.Handler {
	var mu sync.Mutex
	entries := make(map[string]*rateEntry)
	lastCleanup := time.Now()

	return func(c fiber.Ctx) error {
		key := keyFn(c)
		if key == "" {
			key = c.IP()
		}

		now := time.Now()
		mu.Lock()
		if now.Sub(lastCleanup) > 5*time.Minute {
			for k, v := range entries {
				if now.After(v.resetAt) {
					delete(entries, k)
				}
			}
			lastCleanup = now
		}

		entry, ok := entries[key]
		if !ok || now.After(entry.resetAt) {
			entry = &rateEntry{count: 0, resetAt: now.Add(window)}
			entries[key] = entry
		}
		entry.count++
		remaining := maxRequests - entry.count
		resetAt := entry.resetAt
		mu.Unlock()

		c.Set("X-RateLimit-Limit", fmt.Sprintf("%d", maxRequests))
		if remaining < 0 {
			c.Set("X-RateLimit-Remaining", "0")
			c.Set("Retry-After", fmt.Sprintf("%d", int(time.Until(resetAt).Seconds())+1))
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"error":   "rate_limit_exceeded",
				"message": "Demasiadas solicitudes. Intenta nuevamente en unos segundos.",
			})
		}

		c.Set("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		return c.Next()
	}
}

// TenantRateLimit enforces the tenant's configured api_rate_limit per window.
func TenantRateLimit(db *sql.DB, defaultMax int, window time.Duration) fiber.Handler {
	var mu sync.Mutex
	entries := make(map[string]*rateEntry)
	lastCleanup := time.Now()

	getLimit := func(tid uint) int {
		if db == nil || tid == 0 {
			return defaultMax
		}
		now := time.Now()
		tenantRateMu.RLock()
		cached, ok := tenantRateCache[tid]
		tenantRateMu.RUnlock()
		if ok && now.Before(cached.expiresAt) {
			if cached.limit > 0 {
				return cached.limit
			}
			return defaultMax
		}
		var lim int
		var active bool
		if err := db.QueryRow(`SELECT COALESCE(api_rate_limit, $2), COALESCE(is_active, true) FROM tenants WHERE id = $1`, tid, defaultMax).Scan(&lim, &active); err != nil {
			return defaultMax
		}
		tenantRateMu.Lock()
		tenantRateCache[tid] = tenantRateCfgEntry{limit: lim, isActive: active, expiresAt: now.Add(30 * time.Second)}
		tenantRateMu.Unlock()
		if lim > 0 {
			return lim
		}
		return defaultMax
	}

	return func(c fiber.Ctx) error {
		tid := GetTenantID(c)
		maxRequests := getLimit(tid)
		key := fmt.Sprintf("tenant:%d:key:%s", tid, c.Get("X-API-Key"))
		if c.Get("X-API-Key") == "" {
			key = fmt.Sprintf("tenant:%d:user:%d", tid, GetUserID(c))
		}

		now := time.Now()
		mu.Lock()
		if now.Sub(lastCleanup) > 5*time.Minute {
			for k, v := range entries {
				if now.After(v.resetAt) {
					delete(entries, k)
				}
			}
			lastCleanup = now
		}
		entry, ok := entries[key]
		if !ok || now.After(entry.resetAt) {
			entry = &rateEntry{count: 0, resetAt: now.Add(window)}
			entries[key] = entry
		}
		entry.count++
		remaining := maxRequests - entry.count
		resetAt := entry.resetAt
		mu.Unlock()

		c.Set("X-RateLimit-Limit", fmt.Sprintf("%d", maxRequests))
		if remaining < 0 {
			c.Set("X-RateLimit-Remaining", "0")
			c.Set("Retry-After", fmt.Sprintf("%d", int(time.Until(resetAt).Seconds())+1))
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"error":   "rate_limit_exceeded",
				"message": "Has alcanzado el límite de peticiones de tu plan.",
			})
		}
		c.Set("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		return c.Next()
	}
}

// Idempotency caches and replays responses strictly scoped by tenant_id + sender_id + scope + key.
func Idempotency(db *sql.DB, scope string) fiber.Handler {
	return func(c fiber.Ctx) error {
		idemKey := strings.TrimSpace(c.Get("Idempotency-Key"))
		if idemKey == "" || db == nil {
			return c.Next()
		}
		if len(idemKey) > 120 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":   "invalid_idempotency_key",
				"message": "Idempotency-Key excede 120 caracteres",
			})
		}

		tenantID, err := WriteTenantID(c)
		if err != nil || tenantID == 0 {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "missing_tenant",
				"message": "Contexto de empresa requerido",
			})
		}
		senderID := GetSenderID(c)
		scopedKey := fmt.Sprintf("t:%d:s:%d:%s:%s", tenantID, senderID, scope, idemKey)

		bodySum := sha256.Sum256(c.Body())
		reqHash := hex.EncodeToString(bodySum[:])

		var savedStatus int
		var savedBody []byte
		var savedHash sql.NullString
		err = db.QueryRow(`
			SELECT response_status, response_body, request_hash
			FROM idempotency_keys
			WHERE tenant_id = $1 AND key = $2 AND expires_at > CURRENT_TIMESTAMP
		`, tenantID, scopedKey).Scan(&savedStatus, &savedBody, &savedHash)
		if err == nil {
			if savedHash.Valid && savedHash.String != "" && savedHash.String != reqHash {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{
					"error":   "idempotency_conflict",
					"message": "Idempotency-Key ya fue usada con un payload diferente",
				})
			}
			c.Set("X-Idempotent-Replayed", "true")
			c.Set("Content-Type", "application/json")
			return c.Status(savedStatus).Send(savedBody)
		}

		if err := c.Next(); err != nil {
			return err
		}

		status := c.Response().StatusCode()
		respBody := c.Response().Body()
		if status >= 200 && status < 500 && json.Valid(respBody) {
			_, _ = db.Exec(`
				INSERT INTO idempotency_keys (tenant_id, key, scope, request_hash, response_status, response_body)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (tenant_id, key) DO NOTHING
			`, tenantID, scopedKey, scope, reqHash, status, respBody)
		}

		return nil
	}
}

// GetScope returns the full tenantctx.Scope set by JWTAuthWithDB or APIKeyAuth.
func GetScope(c fiber.Ctx) tenantctx.Scope {
	if s, ok := c.Locals("tenant_scope").(tenantctx.Scope); ok {
		return s
	}
	role, _ := c.Locals("user_role").(string)
	tid, _ := c.Locals("tenant_id").(uint)
	isSuper := strings.EqualFold(role, "superadmin")
	var filterTID uint
	if !isSuper {
		filterTID = tid
	}
	return tenantctx.Scope{
		TenantID:       tid,
		FilterTenantID: filterTID,
		IsSuperAdmin:   isSuper,
		UserID:         GetUserID(c),
		Role:           strings.ToLower(role),
		DriverID:       GetDriverID(c),
	}
}

// RequestContext returns ctx.Context() enriched with the authenticated tenantctx.Scope.
func RequestContext(c fiber.Ctx) context.Context {
	return tenantctx.WithScope(c.Context(), GetScope(c))
}

// IsSuperAdmin reports whether the authenticated caller is the platform owner.
func IsSuperAdmin(c fiber.Ctx) bool {
	if s, ok := c.Locals("is_superadmin").(bool); ok {
		return s
	}
	return strings.EqualFold(GetUserRole(c), "superadmin")
}

// FilterTenantID returns (tenantID, isGlobal).
// For superadmin without X-Tenant-ID, returns (0, true) so queries span all tenants.
// For all other users, returns (userTenantID, false).
func FilterTenantID(c fiber.Ctx) (uint, bool) {
	return GetScope(c).EffectiveTenantID()
}

// WriteTenantID returns the concrete tenant ID to stamp on newly created records.
// Fails closed if missing (never defaults to 1).
func WriteTenantID(c fiber.Ctx) (uint, error) {
	return GetScope(c).WriteTenantID()
}

// GetTenantID returns the effective concrete tenant ID (or 0 if missing — fail-closed, no fallback to 1).
func GetTenantID(c fiber.Ctx) uint {
	tid, _ := WriteTenantID(c)
	return tid
}

func GetUserID(c fiber.Ctx) uint {
	if uid, ok := c.Locals("user_id").(uint); ok {
		return uid
	}
	return 0
}

func GetUserRole(c fiber.Ctx) string {
	role, _ := c.Locals("user_role").(string)
	return role
}

func GetDriverID(c fiber.Ctx) *uint {
	if did, ok := c.Locals("driver_id").(*uint); ok && did != nil {
		return did
	}
	return nil
}

func GetSenderID(c fiber.Ctx) uint {
	if sid, ok := c.Locals("sender_id").(uint); ok && sid > 0 {
		return sid
	}
	if sidPtr, ok := c.Locals("sender_id").(*uint); ok && sidPtr != nil && *sidPtr > 0 {
		return *sidPtr
	}
	return 0
}

func extractJWTToken(c fiber.Ctx) string {
	authHeader := c.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}
	if cookie := c.Cookies("protrack_token"); cookie != "" {
		return cookie
	}
	return ""
}

func extractAPIKey(c fiber.Ctx) string {
	return strings.TrimSpace(c.Get("X-API-Key"))
}

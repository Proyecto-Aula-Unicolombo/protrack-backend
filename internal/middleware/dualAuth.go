package middleware

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/externalServices/services"

	"github.com/gofiber/fiber/v3"
)

// JWTAuth validates internal access tokens (rejects refresh and public tracking tokens).
func JWTAuth(jwtService *auth.JWTService) fiber.Handler {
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

		c.Locals("user_id", claims.UserID)
		c.Locals("tenant_id", claims.TenantID)
		c.Locals("user_email", claims.Email)
		c.Locals("user_role", claims.Role)
		c.Locals("driver_id", claims.DriverID)
		c.Locals("sender_id", claims.SenderID)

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

// APIKeyAuth validates B2B X-API-Key header.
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
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_api_key",
				"message": "Invalid or inactive API key",
			})
		}

		c.Locals("sender_id", sender.ID)
		c.Locals("tenant_id", sender.TenantID)
		c.Locals("sender_document", sender.Document)
		c.Locals("sender_name", sender.Name)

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

// Idempotency caches and replays responses keyed by Idempotency-Key header (RN-16 / RN-27).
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

		scopedKey := scope + ":" + idemKey
		bodySum := sha256.Sum256(c.Body())
		reqHash := hex.EncodeToString(bodySum[:])

		var savedStatus int
		var savedBody []byte
		var savedHash sql.NullString
		err := db.QueryRow(`
			SELECT response_status, response_body, request_hash
			FROM idempotency_keys
			WHERE key = $1 AND expires_at > CURRENT_TIMESTAMP
		`, scopedKey).Scan(&savedStatus, &savedBody, &savedHash)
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
				INSERT INTO idempotency_keys (key, scope, request_hash, response_status, response_body)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (key) DO NOTHING
			`, scopedKey, scope, reqHash, status, respBody)
		}

		return nil
	}
}

func GetTenantID(c fiber.Ctx) uint {
	if tid, ok := c.Locals("tenant_id").(uint); ok && tid > 0 {
		return tid
	}
	return 1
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

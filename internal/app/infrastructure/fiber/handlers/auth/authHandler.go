package auth

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	authApp "protrack-backend/internal/app/application/auth"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/security"
	jwtSvc "protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type LoginRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	TenantSlug string `json:"tenant_slug,omitempty"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type AuthHandler struct {
	loginUseCase *authApp.LoginUseCase
	jwtService   *jwtSvc.JWTService
	db           *sql.DB
}

func NewAuthHandler(loginUseCase *authApp.LoginUseCase, jwtService *jwtSvc.JWTService, db *sql.DB) *AuthHandler {
	return &AuthHandler{
		loginUseCase: loginUseCase,
		jwtService:   jwtService,
		db:           db,
	}
}

func (h *AuthHandler) Login(ctx fiber.Ctx) error {
	var req LoginRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "Invalid request body",
		})
	}

	slug := strings.TrimSpace(req.TenantSlug)
	if slug == "" {
		slug = strings.TrimSpace(ctx.Get("X-Tenant-Slug"))
	}

	output, err := h.loginUseCase.Execute(authApp.LoginInput{
		Email:      strings.TrimSpace(req.Email),
		Password:   req.Password,
		TenantSlug: slug,
	})
	if err != nil {
		return h.handleLoginError(ctx, err)
	}

	h.setAuthCookie(ctx, output.Token)
	return ctx.Status(fiber.StatusOK).JSON(output)
}

func (h *AuthHandler) Refresh(ctx fiber.Ctx) error {
	var req RefreshRequest
	if err := ctx.Bind().Body(&req); err != nil || strings.TrimSpace(req.RefreshToken) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "refresh_token es requerido",
		})
	}

	claims, err := h.jwtService.ValidateToken(req.RefreshToken)
	if err != nil || claims.TokenType != jwtSvc.TokenTypeRefresh {
		return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
			Error:   "invalid_refresh_token",
			Message: "Refresh token inválido o expirado",
		})
	}

	tenantID := claims.TenantID
	role := claims.Role
	email := claims.Email
	driverID := claims.DriverID
	senderID := claims.SenderID

	var tx *sql.Tx
	if h.db != nil {
		tx, err = h.db.BeginTx(ctx.Context(), nil)
		if err != nil {
			return ctx.SendStatus(503)
		}
		defer tx.Rollback()
		err = tx.QueryRow("UPDATE refresh_tokens SET revoked_at=now() WHERE token_hash=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at>now() RETURNING login_session_id", security.HashToken(req.RefreshToken), claims.UserID).Scan(&claims.LoginSession)
		if err == sql.ErrNoRows {
			return ctx.Status(401).JSON(ErrorResponse{Error: "refresh_token_revoked", Message: "Sesión expirada"})
		}
		if err != nil {
			return ctx.SendStatus(503)
		}
		// Always re-verify active user + tenant + current role in DB
		var userActive, tenantActive bool
		var dbDriver, dbSender sql.NullInt64
		err := tx.QueryRow(`
			SELECT u.tenant_id, u.email, u.role, COALESCE(u.is_active, false), COALESCE(t.is_active, false),
			       d.id, s.id
			FROM users u
			JOIN tenants t ON t.id = u.tenant_id
			LEFT JOIN drivers d ON d.iduser = u.id
			LEFT JOIN senders s ON s.user_id = u.id AND s.tenant_id = u.tenant_id AND s.is_active = true
			WHERE u.id = $1
		`, claims.UserID).Scan(&tenantID, &email, &role, &userActive, &tenantActive, &dbDriver, &dbSender)
		if err != nil || !userActive {
			return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
				Error:   "account_inactive",
				Message: "Tu cuenta ya no está activa",
			})
		}
		if !tenantActive && role != "superadmin" {
			return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
				Error:   "tenant_suspended",
				Message: "La empresa se encuentra suspendida",
			})
		}
		if dbDriver.Valid {
			v := uint(dbDriver.Int64)
			driverID = &v
		} else {
			driverID = nil
		}
		if dbSender.Valid {
			v := uint(dbSender.Int64)
			senderID = &v
		} else {
			senderID = nil
		}
	}

	token, err := h.jwtService.GenerateTokenWithContext(claims.UserID, tenantID, email, role, driverID, senderID, claims.LoginSession)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "token_error",
			Message: "No se pudo renovar el token",
		})
	}
	refresh, err := h.jwtService.GenerateRefreshToken(claims.UserID, tenantID, email, role, driverID, senderID, claims.LoginSession)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "token_error",
			Message: "No se pudo renovar el refresh token",
		})
	}

	if h.db != nil {
		_, err = tx.Exec(`
			INSERT INTO refresh_tokens (user_id, tenant_id, token_hash, expires_at,login_session_id)
			VALUES ($1, $2, $3, $4,$5)
		`, claims.UserID, tenantID, security.HashToken(refresh), time.Now().UTC().Add(7*24*time.Hour), claims.LoginSession)
		if err != nil || tx.Commit() != nil {
			return ctx.SendStatus(503)
		}
	}

	h.setAuthCookie(ctx, token)
	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"token":         token,
		"refresh_token": refresh,
	})
}

func (h *AuthHandler) Me(ctx fiber.Ctx) error {
	userID := middleware.GetUserID(ctx)
	if userID == 0 || h.db == nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
			Error:   "unauthorized",
			Message: "No autenticado",
		})
	}

	var resp authApp.UserResponse
	var phone, license sql.NullString
	var driverID, senderID sql.NullInt64
	var tName, tSlug, tPlan, tPrimary, tSecondary, tCurr, tTZ, tPrefix string
	var tLogo, subStatus sql.NullString
	var trialEnds, periodEnd sql.NullTime
	var cancelAtEnd sql.NullBool
	var tTaxRate, tLat, tLng float64
	var tActive bool
	var tFeaturesRaw []byte

	err := h.db.QueryRow(`
		SELECT u.id, u.tenant_id, u.name, u.lastname, u.email, u.role,
		       d.id, d.phonenumber, d.license, s.id,
		       t.name, t.slug, t.plan, t.logo_url,
		       COALESCE(t.primary_color, '#0B5FFF'), COALESCE(t.secondary_color, '#0F172A'),
		       COALESCE(t.currency, 'COP'), COALESCE(t.timezone, 'America/Bogota'),
		       COALESCE(t.tax_rate, 0.19), COALESCE(t.default_lat, 10.3910), COALESCE(t.default_lng, -75.4794),
		       COALESCE(t.package_prefix, 'PTK'), COALESCE(t.is_active, true), COALESCE(t.features, '{}'::jsonb),
		       t.trial_ends_at, ts.status, ts.current_period_end, ts.cancel_at_period_end
		FROM users u
		JOIN tenants t ON t.id = u.tenant_id
		LEFT JOIN tenant_subscriptions ts ON ts.tenant_id = t.id
		LEFT JOIN drivers d ON d.iduser = u.id
		LEFT JOIN senders s ON s.user_id = u.id AND s.tenant_id = u.tenant_id
		WHERE u.id = $1
	`, userID).Scan(
		&resp.ID, &resp.TenantID, &resp.Name, &resp.LastName, &resp.Email, &resp.Role,
		&driverID, &phone, &license, &senderID,
		&tName, &tSlug, &tPlan, &tLogo,
		&tPrimary, &tSecondary, &tCurr, &tTZ,
		&tTaxRate, &tLat, &tLng, &tPrefix, &tActive, &tFeaturesRaw,
		&trialEnds, &subStatus, &periodEnd, &cancelAtEnd,
	)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
			Error:   "user_not_found",
			Message: "Usuario no encontrado",
		})
	}
	if driverID.Valid {
		v := uint(driverID.Int64)
		resp.DriverID = &v
	}
	if senderID.Valid {
		v := uint(senderID.Int64)
		resp.SenderID = &v
	}
	features := map[string]interface{}{}
	_ = json.Unmarshal(tFeaturesRaw, &features)

	tenantPayload := fiber.Map{
		"id":                   resp.TenantID,
		"name":                 tName,
		"slug":                 tSlug,
		"plan":                 tPlan,
		"logo_url":             tLogo.String,
		"primary_color":        tPrimary,
		"secondary_color":      tSecondary,
		"currency":             tCurr,
		"timezone":             tTZ,
		"tax_rate":             tTaxRate,
		"default_lat":          tLat,
		"default_lng":          tLng,
		"package_prefix":       tPrefix,
		"is_active":            tActive,
		"features":             features,
		"subscription_status":  subStatus.String,
		"cancel_at_period_end": cancelAtEnd.Bool,
	}
	if trialEnds.Valid {
		tenantPayload["trial_ends_at"] = trialEnds.Time.Format(time.RFC3339)
	}
	if periodEnd.Valid {
		tenantPayload["current_period_end"] = periodEnd.Time.Format(time.RFC3339)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"user":         resp,
		"phone_number": phone.String,
		"num_licence":  license.String,
		"tenant":       tenantPayload,
	})
}

func (h *AuthHandler) Logout(ctx fiber.Ctx) error {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = ctx.Bind().Body(&req)
	if h.db != nil {
		if rt := strings.TrimSpace(req.RefreshToken); rt != "" {
			if _, err := h.db.Exec(`WITH ended AS (UPDATE refresh_tokens SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL RETURNING login_session_id,user_id)
UPDATE tracking_sessions SET revoked_at=now() WHERE (login_session_id IN (SELECT login_session_id FROM ended) OR (login_session_id IS NULL AND user_id IN (SELECT user_id FROM ended))) AND revoked_at IS NULL`, security.HashToken(rt)); err != nil {
				return ctx.SendStatus(503)
			}
		}
		if uid := middleware.GetUserID(ctx); uid > 0 {
			middleware.InvalidateUserAuthCache(uid)
		}
	}
	ctx.Cookie(&fiber.Cookie{
		Name:     "protrack_token",
		Value:    "",
		Expires:  time.Now().Add(-1 * time.Hour),
		HTTPOnly: true,
		SameSite: "Lax",
		Path:     "/",
	})
	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Sesión cerrada correctamente",
	})
}

func (h *AuthHandler) RegisterFCMToken(ctx fiber.Ctx) error {
	userID := middleware.GetUserID(ctx)
	var req struct {
		FCMToken string `json:"fcm_token"`
	}
	if err := ctx.Bind().Body(&req); err != nil || strings.TrimSpace(req.FCMToken) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "fcm_token es requerido",
		})
	}
	if h.db != nil {
		_, _ = h.db.Exec(`UPDATE users SET fcm_token = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`, strings.TrimSpace(req.FCMToken), userID)
	}
	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{"message": "Token FCM registrado"})
}

func (h *AuthHandler) setAuthCookie(ctx fiber.Ctx, token string) {
	isProd := strings.EqualFold(os.Getenv("APP_ENV"), "production")
	ctx.Cookie(&fiber.Cookie{
		Name:     "protrack_token",
		Value:    token,
		Expires:  time.Now().Add(24 * time.Hour),
		HTTPOnly: true,
		Secure:   isProd,
		SameSite: "Lax",
		Path:     "/",
	})
}

func (h *AuthHandler) handleLoginError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, authApp.ErrInactiveAccount):
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "account_inactive",
			Message: "Tu cuenta está desactivada. Contacta al administrador.",
		})
	case errors.Is(err, authApp.ErrTenantSuspended):
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "tenant_suspended",
			Message: "La cuenta de tu empresa está suspendida. Contacta a soporte.",
		})
	case errors.Is(err, authApp.ErrTenantMismatch):
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "tenant_mismatch",
			Message: "Tu usuario no pertenece a esta empresa",
		})
	case errors.Is(err, authApp.ErrInvalidCredentials), errors.Is(err, adapters.ErrUserNotFound):
		return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
			Error:   "invalid_credentials",
			Message: "Correo o contraseña incorrectos",
		})
	case errors.Is(err, authApp.ErrEmptyCredentials):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "empty_credentials",
			Message: "Correo y contraseña son requeridos",
		})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_server_error",
			Message: "No se pudo procesar el inicio de sesión",
		})
	}
}

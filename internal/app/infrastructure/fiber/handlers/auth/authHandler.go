package auth

import (
	"database/sql"
	"errors"
	"os"
	authApp "protrack-backend/internal/app/application/auth"
	"protrack-backend/internal/app/infrastructure/adapters"
	jwtSvc "protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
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

	output, err := h.loginUseCase.Execute(authApp.LoginInput{
		Email:    strings.TrimSpace(req.Email),
		Password: req.Password,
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

	token, err := h.jwtService.GenerateTokenWithContext(claims.UserID, claims.TenantID, claims.Email, claims.Role, claims.DriverID, claims.SenderID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "token_error",
			Message: "No se pudo renovar el token",
		})
	}
	refresh, err := h.jwtService.GenerateRefreshToken(claims.UserID, claims.TenantID, claims.Email, claims.Role, claims.DriverID, claims.SenderID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "token_error",
			Message: "No se pudo renovar el refresh token",
		})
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

	err := h.db.QueryRow(`
		SELECT u.id, COALESCE(u.tenant_id, 1), u.name, u.lastname, u.email, u.role,
		       d.id, d.phonenumber, d.license, s.id
		FROM users u
		LEFT JOIN drivers d ON d.iduser = u.id
		LEFT JOIN senders s ON s.user_id = u.id
		WHERE u.id = $1
	`, userID).Scan(&resp.ID, &resp.TenantID, &resp.Name, &resp.LastName, &resp.Email, &resp.Role, &driverID, &phone, &license, &senderID)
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

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"user":         resp,
		"phone_number": phone.String,
		"num_licence":  license.String,
	})
}

func (h *AuthHandler) Logout(ctx fiber.Ctx) error {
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

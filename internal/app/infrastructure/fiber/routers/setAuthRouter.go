package routers

import (
	"database/sql"
	authApp "protrack-backend/internal/app/application/auth"
	"protrack-backend/internal/app/infrastructure/adapters"
	authHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/auth"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"time"

	"github.com/gofiber/fiber/v3"
)

func SetAuthRouter(router fiber.Router, db *sql.DB, jwtService *auth.JWTService) {
	userRepo := adapters.NewUserRepositoryPostgres(db)
	driverRepo := adapters.NewDriverRepositoryAdapter(db)

	loginUC := authApp.NewLoginUseCase(userRepo, driverRepo, jwtService, db)
	handler := authHandler.NewAuthHandler(loginUC, jwtService, db)

	authGroup := router.Group("/auth")
	loginLimiter := middleware.RateLimit(20, time.Minute, func(c fiber.Ctx) string { return "login:" + c.IP() })
	authGroup.Post("/login", loginLimiter, handler.Login)
	authGroup.Post("/refresh", loginLimiter, handler.Refresh)
	authGroup.Post("/logout", handler.Logout)
	authGroup.Get("/me", middleware.JWTAuth(jwtService), handler.Me)
	authGroup.Post("/fcm-token", middleware.JWTAuth(jwtService), handler.RegisterFCMToken)
}

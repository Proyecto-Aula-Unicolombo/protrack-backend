package routers

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	internalServices "protrack-backend/internal/app/domain/services"
	"protrack-backend/internal/app/infrastructure/adapters/output/smtp"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/app/infrastructure/audit"
	"protrack-backend/internal/app/infrastructure/config"
	analyticsHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/analytics"
	b2bHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/b2b"
	routingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/routing"
	saasHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/saas"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/externalServices/services"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/static"
)

type RouterDeps struct {
	Ctx               context.Context
	DB                *sql.DB
	Cfg               *config.Config
	GenerateReportSvc *internalServices.GenerateReportService
	StorageSvc        *storage.StorageService
	EmailSender       *smtp.EmailSender
	QueueProvider     string
	QueueHealthy      func() bool
	RabbitHealthy     func() bool
}

func SetupRouters(app *fiber.App, deps RouterDeps) {
	cfg := deps.Cfg
	db := deps.DB

	// Security headers (OWASP)
	app.Use(middleware.SecurityHeaders())

	// Hardened CORS (explicit origins in production; includes X-Tenant-ID & X-Tenant-Slug)
	allowedSet := make(map[string]struct{}, len(cfg.AllowedOrigins))
	allowWildcard := false
	for _, o := range cfg.AllowedOrigins {
		if o == "*" {
			allowWildcard = true
		}
		allowedSet[o] = struct{}{}
	}
	isDev := !strings.EqualFold(cfg.AppEnv, "production")

	app.Use(cors.New(cors.Config{
		AllowOriginsFunc: func(origin string) bool {
			if origin == "" || allowWildcard {
				return true
			}
			if _, ok := allowedSet[origin]; ok {
				return true
			}
			if isDev && (strings.HasPrefix(origin, "http://localhost") || strings.HasPrefix(origin, "http://127.0.0.1")) {
				return true
			}
			return false
		},
		AllowCredentials: true,
		AllowHeaders: []string{
			"Origin",
			"Content-Type",
			"Accept",
			"Authorization",
			"X-API-Key",
			"Idempotency-Key",
			"X-Tenant-ID",
			"X-Tenant-Slug",
			"Upgrade",
			"Connection",
			"Sec-WebSocket-Key",
			"Sec-WebSocket-Version",
			"Sec-WebSocket-Protocol",
			"Sec-WebSocket-Extensions",
		},
		AllowMethods: []string{
			fiber.MethodGet,
			fiber.MethodPost,
			fiber.MethodHead,
			fiber.MethodPut,
			fiber.MethodDelete,
			fiber.MethodPatch,
			fiber.MethodOptions,
		},
		ExposeHeaders: []string{
			"Upgrade",
			"Connection",
			"Sec-WebSocket-Accept",
			"X-RateLimit-Limit",
			"X-RateLimit-Remaining",
			"X-Idempotent-Replayed",
		},
	}))

	// Health & Readiness probes (Docker / Kubernetes / Load Balancer)
	app.Get("/health", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok", "service": "protrack-api"})
	})
	app.Get("/ready", func(c fiber.Ctx) error {
		dbOK := db != nil && db.Ping() == nil
		queueProvider := deps.QueueProvider
		if queueProvider == "" {
			queueProvider = "rabbitmq"
		}
		rabbitOK := false
		if deps.RabbitHealthy != nil {
			rabbitOK = deps.RabbitHealthy()
		} else if queueProvider == "rabbitmq" {
			rabbitOK = true
		}
		queueOK := rabbitOK
		if deps.QueueHealthy != nil {
			queueOK = deps.QueueHealthy()
		}
		status := http.StatusOK
		if !dbOK {
			status = http.StatusServiceUnavailable
		}
		return c.Status(status).JSON(fiber.Map{
			"status":         map[bool]string{true: "ready", false: "degraded"}[dbOK],
			"postgres":       dbOK,
			"queue_provider": queueProvider,
			"queue":          queueOK,
			"rabbitmq":       rabbitOK,
		})
	})

	// Serve local uploads unauthenticated only in development; in production use /api/v1/media/* or signed URLs
	if deps.StorageSvc != nil && isDev {
		app.Use("/uploads", static.New(deps.StorageSvc.LocalDir()))
	}

	// Core services
	jwtService := auth.NewJWTService(cfg.JWTSecret)
	apiKeyService := services.NewAPIKeyService(db)
	auditSvc := audit.NewAuditService(db)

	// Authenticated, tenant-isolated WebSocket Hub (verifies active user/tenant & order ownership)
	wsOrigins := cfg.AllowedOrigins
	if isDev {
		wsOrigins = []string{"*"}
	}
	hub := ws.NewHub(jwtService, wsOrigins, db)
	hub.Connect(deps.Ctx)
	go hub.Run()
	app.Get("/api/v1/ws", hub.HandleWebSocketConnection)

	// Start periodic trial / subscription expiration & dunning worker when app context is provided
	if deps.Ctx != nil && db != nil {
		saas.NewSubscriptionWorker(db, hub).Start(deps.Ctx, 15*time.Minute)
	}

	// Platform Handlers & Quota / Feature Flag Guard
	quotaSvc := saas.NewQuotaService(db)
	b2bH := b2bHandler.NewB2BPlatformHandler(db, apiKeyService, deps.StorageSvc, deps.EmailSender, cfg)
	saasH := saasHandler.NewSaaSHandler(db, cfg, deps.EmailSender, hub)

	// External B2B Gateway (X-API-Key + Per-Tenant Rate Limit + Tenant-Scoped Idempotency + HMAC Webhooks)
	external := app.Group("/external")
	SetExternalRouter(external, db, apiKeyService, deps.StorageSvc)
	external.Post("/webhooks/ecommerce/:platform/:senderId", b2bH.ReceiveEcommerceWebhook)
	external.Post("/webhooks/payments", saasH.PaymentWebhook)

	// Shared RoutingHandler (reuses in-memory OSRM geometry cache across public & admin tracking)
	routingH := routingHandler.NewRoutingHandler(db, cfg.Maps)

	// Public API v1 (Auth + Public B2C Tracking + SaaS Onboarding / Plans / Branding / Password Reset)
	apiv1 := app.Group("/api/v1")
	gps := gpsAPI{db, hub}
	apiv1.Post("/tracks/positions", gps.positions)
	SetAuthRouter(apiv1, db, jwtService, hub)
	SetPublicTrackingRouter(apiv1, db, jwtService, deps.StorageSvc, routingH)

	pubAuthLimiter := middleware.RateLimit(20, time.Minute, func(c fiber.Ctx) string { return "pub-saas:" + c.IP() })
	apiv1.Get("/public/plans", hub.PublicPlans(saasH.ListPublicPlans))
	apiv1.Get("/public/branding/:slug", saasH.GetPublicBranding)
	apiv1.Get("/public/branding", saasH.GetPublicBranding)
	apiv1.Post("/onboarding/register", pubAuthLimiter, saasH.RegisterCompany)
	apiv1.Post("/auth/forgot-password", pubAuthLimiter, saasH.ForgotPassword)
	apiv1.Post("/auth/reset-password", pubAuthLimiter, saasH.ResetPassword)
	apiv1.Post("/invitations/accept", pubAuthLimiter, saasH.AcceptInvitation)

	// Protected Internal API v1 (JWT + DB active/tenant check + RBAC + RN-35 Auto Audit)
	SetUserRouter(apiv1, db, jwtService)
	protected := apiv1.Group("", middleware.JWTAuthWithDB(jwtService, db))
	protected.Use(auditSvc.Middleware())

	// Tenant-isolated authenticated local media endpoint
	if deps.StorageSvc != nil {
		protected.Get("/media/*", func(c fiber.Ctx) error {
			relPath := strings.TrimLeft(c.Params("*"), "/")
			if strings.Contains(relPath, "..") {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_path"})
			}
			if fileTenant, ok := storage.ExtractTenantIDFromKey(relPath); ok {
				if !middleware.GetScope(c).CanAccessTenant(fileTenant) {
					return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "cross_tenant_denied"})
				}
			} else if !middleware.IsSuperAdmin(c) {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden"})
			}
			fullPath := filepath.Join(deps.StorageSvc.LocalDir(), filepath.FromSlash(relPath))
			return c.SendFile(fullPath)
		})
	}

	SetPackageRouter(protected, db, deps.StorageSvc)
	sessions := protected.Group("/tracks/sessions", middleware.RequireRoles("driver"))
	sessions.Post("/", gps.session)
	sessions.Post("/history", gps.history)
	sessions.Post("/:id/renew", gps.session)
	sessions.Delete("/:id", gps.close)
	SetTrackRouter(protected, db, hub)
	SetVehicleRouter(protected, db)
	SetOrderRouter(protected, db)
	SetDriverRouter(protected, db)
	SetDeliveryRouter(protected, db, deps.GenerateReportSvc, deps.StorageSvc, hub)
	SetTrackingRouter(protected, db, jwtService, deps.StorageSvc, hub)

	// Media uploads (any authenticated operator/driver)
	protected.Post("/uploads", middleware.RequireRoles("admin", "coord", "driver"), b2bH.UploadFile)

	// Analytics KPIs, Exports (PDF/CSV) & Audit Logs (Horizon 1 + RN-35)
	analyticsH := analyticsHandler.NewAnalyticsHandler(db, auditSvc)
	adminCoord := middleware.RequireRoles("admin", "coord")
	protected.Get("/analytics/kpis", adminCoord, analyticsH.GetKPIs)
	protected.Get("/reports/export", adminCoord, quotaSvc.RequireFeature("audit_export"), analyticsH.ExportReport)
	protected.Get("/audit-logs", middleware.RequireRoles("admin"), quotaSvc.RequireFeature("audit_export"), analyticsH.ListAuditLogs)

	// Intelligence, Route Optimization (VRP), Dynamic ETA & Geocoding (Horizon 2)
	routingGroup := protected.Group("/routing")
	routingGroup.Post("/optimize", adminCoord, quotaSvc.RequireFeature("vrp_routing"), routingH.OptimizeRoute)
	routingGroup.Post("/auto-assign", adminCoord, quotaSvc.RequireFeature("vrp_routing"), routingH.SuggestAssignment)
	routingGroup.Get("/order/:id/eta", middleware.RequireRoles("admin", "coord", "driver"), routingH.GetOrderETA)
	routingGroup.Get("/order/:id/geometry", middleware.RequireRoles("admin", "coord", "driver"), routingH.GetOrderGeometry)
	routingGroup.Get("/geocode", middleware.RequireRoles("admin", "coord", "driver"), routingH.ForwardGeocode)
	routingGroup.Get("/reverse", middleware.RequireRoles("admin", "coord", "driver"), routingH.ReverseGeocode)

	// B2B Senders Management & Consolidated Billing (Horizon 3)
	sendersGroup := protected.Group("/senders", adminCoord)
	sendersGroup.Get("/", b2bH.ListSenders)
	sendersGroup.Post("/", b2bH.CreateSender)
	sendersGroup.Post("/:id/rotate-key", b2bH.RotateSenderKey)
	sendersGroup.Patch("/:id/status", b2bH.ToggleSenderStatus)

	// B2B Self-Service Portal (for role="sender" + admins; gated by b2b_portal feature)
	b2bPortal := protected.Group("/b2b", middleware.RequireRoles("sender", "admin", "coord"), quotaSvc.RequireFeature("b2b_portal"))
	b2bPortal.Get("/me", b2bH.B2BPortalProfile)
	b2bPortal.Post("/rotate-key", b2bH.B2BPortalRotateOwnKey)
	b2bPortal.Get("/analytics", b2bH.B2BPortalAnalytics)

	// Invoices & Payment Reconciliation (Horizons 3-4)
	invoicesGroup := protected.Group("/invoices", middleware.RequireRoles("sender", "admin", "coord"))
	invoicesGroup.Get("/", b2bH.ListInvoices)
	invoicesGroup.Post("/generate", b2bH.GenerateInvoice)
	invoicesGroup.Post("/:id/pay", adminCoord, b2bH.MarkInvoicePaid)

	// Omnichannel Notifications (Horizon 3: Email always; WhatsApp/SMS/Push gated by omnichannel feature inside handler)
	notifGroup := protected.Group("/notifications", adminCoord)
	notifGroup.Get("/", b2bH.ListNotifications)
	notifGroup.Post("/send", b2bH.SendNotification)

	// E-Commerce Integrations (Horizon 4: Shopify, WooCommerce, VTEX; gated by ecommerce feature)
	ecomGroup := protected.Group("/integrations/ecommerce", adminCoord, quotaSvc.RequireFeature("ecommerce"))
	ecomGroup.Get("/", b2bH.ListEcommerceIntegrations)
	ecomGroup.Post("/", b2bH.CreateEcommerceIntegration)

	// Own Tenant Self-Service Settings, Encrypted Integrations, Invitations, Billing & Export (Tenant Admin)
	tenantGroup := protected.Group("/tenant", middleware.RequireRoles("admin"))
	tenantGroup.Get("/settings", saasH.GetOwnTenantSettings)
	tenantGroup.Put("/settings", saasH.UpdateOwnTenantSettings)
	tenantGroup.Get("/integrations", saasH.ListTenantIntegrations)
	tenantGroup.Put("/integrations", saasH.UpsertTenantIntegration)
	tenantGroup.Get("/invitations", saasH.ListInvitations)
	tenantGroup.Post("/invitations", saasH.CreateInvitation)
	tenantGroup.Get("/subscription", saasH.GetSubscription)
	tenantGroup.Post("/subscription/change-plan", saasH.ChangePlan)
	tenantGroup.Post("/subscription/cancel", saasH.CancelSubscription)
	tenantGroup.Post("/subscription/reactivate", saasH.ReactivateSubscription)
	tenantGroup.Get("/export", saasH.ExportOwnTenantData)

	// Multi-Tenant SaaS Platform Administration — STRICTLY SUPERADMIN ONLY!
	tenantsGroup := protected.Group("/tenants", middleware.RequireSuperAdmin())
	tenantsGroup.Get("/", saasH.ListTenants)
	tenantsGroup.Get("/stats", saasH.GetPlatformStats)
	tenantsGroup.Post("/", saasH.CreateTenant)
	tenantsGroup.Patch("/:id", saasH.UpdateTenant)
	tenantsGroup.Patch("/:id/status", saasH.ToggleTenantStatus)
	tenantsGroup.Get("/:id/export", saasH.ExportTenantData)
}

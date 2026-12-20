package routers

import (
	"database/sql"
	"net/http"
	"strings"

	internalServices "protrack-backend/internal/app/domain/services"
	"protrack-backend/internal/app/infrastructure/adapters/output/smtp"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/app/infrastructure/audit"
	"protrack-backend/internal/app/infrastructure/config"
	analyticsHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/analytics"
	b2bHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/b2b"
	routingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/routing"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/externalServices/services"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/static"
)

type RouterDeps struct {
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

	// Hardened CORS (explicit origins in production; includes X-API-Key & Idempotency-Key)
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

	// Serve local uploads (when STORAGE_PROVIDER=local or fallback)
	if deps.StorageSvc != nil {
		app.Use("/uploads", static.New(deps.StorageSvc.LocalDir()))
	}

	// Core services
	jwtService := auth.NewJWTService(cfg.JWTSecret)
	apiKeyService := services.NewAPIKeyService(db)
	auditSvc := audit.NewAuditService(db)

	// Authenticated WebSocket Hub
	wsOrigins := cfg.AllowedOrigins
	if isDev {
		wsOrigins = []string{"*"}
	}
	hub := ws.NewHub(jwtService, wsOrigins)
	go hub.Run()
	app.Get("/api/v1/ws", hub.HandleWebSocketConnection)

	// B2B Platform & E-Commerce Handler
	b2bH := b2bHandler.NewB2BPlatformHandler(db, apiKeyService, deps.StorageSvc, deps.EmailSender, cfg)

	// External B2B Gateway (X-API-Key + Rate Limit + Idempotency + E-commerce Webhooks)
	external := app.Group("/external")
	SetExternalRouter(external, db, apiKeyService, deps.StorageSvc)
	external.Post("/webhooks/ecommerce/:platform/:senderId", b2bH.ReceiveEcommerceWebhook)

	// Public API v1 (Auth + Public B2C Tracking)
	apiv1 := app.Group("/api/v1")
	SetAuthRouter(apiv1, db, jwtService)
	SetPublicTrackingRouter(apiv1, db, jwtService, deps.StorageSvc)

	// Protected Internal API v1 (JWT + RBAC)
	SetUserRouter(apiv1, db, jwtService)
	protected := apiv1.Group("", middleware.JWTAuth(jwtService))

	SetPackageRouter(protected, db, deps.StorageSvc)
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
	protected.Get("/reports/export", adminCoord, analyticsH.ExportReport)
	protected.Get("/audit-logs", middleware.RequireRoles("admin"), analyticsH.ListAuditLogs)

	// Intelligence, Route Optimization (VRP), Dynamic ETA & Geocoding (Horizon 2)
	routingH := routingHandler.NewRoutingHandler(db, cfg.Maps)
	routingGroup := protected.Group("/routing")
	routingGroup.Post("/optimize", adminCoord, routingH.OptimizeRoute)
	routingGroup.Post("/auto-assign", adminCoord, routingH.SuggestAssignment)
	routingGroup.Get("/order/:id/eta", middleware.RequireRoles("admin", "coord", "driver"), routingH.GetOrderETA)
	routingGroup.Get("/geocode", middleware.RequireRoles("admin", "coord", "driver"), routingH.ForwardGeocode)
	routingGroup.Get("/reverse", middleware.RequireRoles("admin", "coord", "driver"), routingH.ReverseGeocode)

	// B2B Senders Management & Consolidated Billing (Horizon 3)
	sendersGroup := protected.Group("/senders", adminCoord)
	sendersGroup.Get("/", b2bH.ListSenders)
	sendersGroup.Post("/", b2bH.CreateSender)
	sendersGroup.Post("/:id/rotate-key", b2bH.RotateSenderKey)
	sendersGroup.Patch("/:id/status", b2bH.ToggleSenderStatus)

	// B2B Self-Service Portal (for role="sender" + admins)
	b2bPortal := protected.Group("/b2b", middleware.RequireRoles("sender", "admin", "coord"))
	b2bPortal.Get("/me", b2bH.B2BPortalProfile)
	b2bPortal.Post("/rotate-key", b2bH.B2BPortalRotateOwnKey)
	b2bPortal.Get("/analytics", b2bH.B2BPortalAnalytics)

	// Invoices & Payment Reconciliation (Horizons 3-4)
	invoicesGroup := protected.Group("/invoices", middleware.RequireRoles("sender", "admin", "coord"))
	invoicesGroup.Get("/", b2bH.ListInvoices)
	invoicesGroup.Post("/generate", b2bH.GenerateInvoice)
	invoicesGroup.Post("/:id/pay", adminCoord, b2bH.MarkInvoicePaid)

	// Omnichannel Notifications (Horizon 3: Email, Push, WhatsApp, SMS)
	notifGroup := protected.Group("/notifications", adminCoord)
	notifGroup.Get("/", b2bH.ListNotifications)
	notifGroup.Post("/send", b2bH.SendNotification)

	// E-Commerce Integrations (Horizon 4: Shopify, WooCommerce, VTEX)
	ecomGroup := protected.Group("/integrations/ecommerce", adminCoord)
	ecomGroup.Get("/", b2bH.ListEcommerceIntegrations)
	ecomGroup.Post("/", b2bH.CreateEcommerceIntegration)

	// Multi-Tenant SaaS Administration (Horizon 4)
	tenantsGroup := protected.Group("/tenants", middleware.RequireRoles("admin", "superadmin"))
	tenantsGroup.Get("/", b2bH.ListTenants)
	tenantsGroup.Post("/", b2bH.CreateTenant)
}

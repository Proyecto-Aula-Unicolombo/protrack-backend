package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/tracking"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	trackingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/tracking"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetTrackingRouter(
	apiv1 fiber.Router,
	db *sql.DB,
	jwtService *auth.JWTService,
	storageSvc *storage.StorageService,
	hub *ws.Hub,
) {
	packageRepo := adapters.NewPackageRepositoryPostgres(db)
	trackRepo := adapters.NewTrackRepositoryPostgres(db)
	orderRepo := adapters.NewOrderRepositoryPostgres(db)
	addressRepo := adapters.NewAddressPackageRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)
	stopRepo := adapters.NewDeliveryStopRepositoryPostgres(db)
	txProvider := adapters.NewSQLTxProvider(db)

	trackPackageUC := tracking.NewTrackPackageUseCase(packageRepo, trackRepo, orderRepo, addressRepo, receiverRepo)
	registerStopUC := tracking.NewRegisterStopUseCase(stopRepo, trackRepo, orderRepo, txProvider)
	listIncidentsUC := tracking.NewListIncidentsUseCase(stopRepo, orderRepo)
	listActiveOrdersUC := tracking.NewListActiveOrdersUseCase(orderRepo, trackRepo)

	handler := trackingHandler.NewTrackingHandler(
		trackPackageUC,
		registerStopUC,
		listIncidentsUC,
		listActiveOrdersUC,
		db,
		jwtService,
		storageSvc,
		hub,
	)

	apiv1.Get("/tracking/package/:packageId", middleware.RequireRoles("admin", "coord", "driver", "sender"), handler.TrackPackageByID)
	apiv1.Post("/stops/register", middleware.RequireRoles("admin", "coord", "driver"), middleware.Idempotency(db, "stops:register"), handler.RegisterStop)

	incidents := apiv1.Group("/incidents")
	incidents.Get("/", middleware.RequireRoles("admin", "coord", "driver"), handler.ListIncidents)
	incidents.Get("/:id", middleware.RequireRoles("admin", "coord", "driver"), handler.GetIncidentByID)
	incidents.Patch("/:id", middleware.RequireRoles("admin", "coord"), handler.UpdateIncidentStatus)

	adminTracking := apiv1.Group("/admin/tracking", middleware.RequireRoles("admin", "coord"))
	adminTracking.Get("/active-orders", handler.ListActiveOrders)
}

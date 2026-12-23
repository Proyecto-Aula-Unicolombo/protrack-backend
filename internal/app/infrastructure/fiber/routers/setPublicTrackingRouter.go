package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/tracking"
	"protrack-backend/internal/app/infrastructure/adapters"
	routingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/routing"
	trackingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/tracking"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"time"

	"github.com/gofiber/fiber/v3"
)

func SetPublicTrackingRouter(apiv1 fiber.Router, db *sql.DB, jwtService *auth.JWTService, storageSvc *storage.StorageService, routingHOpt ...*routingHandler.RoutingHandler) {
	packageRepo := adapters.NewPackageRepositoryPostgres(db)
	trackRepo := adapters.NewTrackRepositoryPostgres(db)
	orderRepo := adapters.NewOrderRepositoryPostgres(db)
	addressRepo := adapters.NewAddressPackageRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)

	trackPackageUC := tracking.NewTrackPackageUseCase(packageRepo, trackRepo, orderRepo, addressRepo, receiverRepo)
	handler := trackingHandler.NewTrackingHandler(trackPackageUC, nil, nil, nil, db, jwtService, storageSvc, nil)

	var routingH *routingHandler.RoutingHandler
	if len(routingHOpt) > 0 && routingHOpt[0] != nil {
		routingH = routingHOpt[0]
	} else {
		routingH = routingHandler.NewRoutingHandler(db, config.MapsConfig{OSRMURL: "https://router.project-osrm.org"})
	}

	pubLimiter := middleware.RateLimit(60, time.Minute, func(c fiber.Ctx) string { return "pubtrack:" + c.IP() })
	apiv1.Get("/public/tracking/:num_package", pubLimiter, handler.TrackPackageByNumber)
	apiv1.Get("/public/tracking/:num_package/geometry", pubLimiter, routingH.GetPublicPackageGeometry)
}

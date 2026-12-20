package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/tracking"
	"protrack-backend/internal/app/infrastructure/adapters"
	trackingHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/tracking"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"time"

	"github.com/gofiber/fiber/v3"
)

func SetPublicTrackingRouter(apiv1 fiber.Router, db *sql.DB, jwtService *auth.JWTService, storageSvc ...*storage.StorageService) {
	packageRepo := adapters.NewPackageRepositoryPostgres(db)
	trackRepo := adapters.NewTrackRepositoryPostgres(db)
	orderRepo := adapters.NewOrderRepositoryPostgres(db)
	addressRepo := adapters.NewAddressPackageRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)

	var st *storage.StorageService
	if len(storageSvc) > 0 {
		st = storageSvc[0]
	}

	trackPackageUC := tracking.NewTrackPackageUseCase(packageRepo, trackRepo, orderRepo, addressRepo, receiverRepo)
	handler := trackingHandler.NewTrackingHandler(trackPackageUC, nil, nil, nil, db, jwtService, st, nil)

	pubLimiter := middleware.RateLimit(60, time.Minute, func(c fiber.Ctx) string { return "pubtrack:" + c.IP() })
	apiv1.Get("/public/tracking/:num_package", pubLimiter, handler.TrackPackageByNumber)
}

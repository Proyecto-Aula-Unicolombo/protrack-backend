package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/tracks"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	tracksHandlers "protrack-backend/internal/app/infrastructure/fiber/handlers/tracksHabdkers"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetTrackRouter(apiv1 fiber.Router, db *sql.DB, hub *ws.Hub) {
	trackRepo := adapters.NewTrackRepositoryPostgres(db)
	trackingRepo := adapters.NewTrackingRepositoryAdapter(db)
	orderRepo := adapters.NewOrderRepositoryPostgres(db)
	driverRepo := adapters.NewDriverRepositoryAdapter(db)

	registerUC := tracks.NewTrackRegisterUseCase(trackingRepo)
	getOrderTracksUC := tracks.NewGetOrderTracksUseCase(trackRepo, orderRepo)
	getActiveDriversLocationsUC := tracks.NewGetActiveDriversLocationsUseCase(trackRepo, orderRepo, driverRepo)

	handler := tracksHandlers.NewTrackHandler(registerUC, getOrderTracksUC, getActiveDriversLocationsUC, hub, db)

	tracksGroup := apiv1.Group("/tracks")
	tracksGroup.Post("/", middleware.RequireRoles("admin", "coord", "driver"), handler.RegisterTrack)
	tracksGroup.Get("/order/:orderId", middleware.RequireRoles("admin", "coord", "driver"), handler.GetOrderTracks)
	tracksGroup.Get("/active-drivers", middleware.RequireRoles("admin", "coord"), handler.GetActiveDriversLocations)
}

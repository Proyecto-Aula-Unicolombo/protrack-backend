package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/vehicles"
	"protrack-backend/internal/app/infrastructure/adapters"
	vehicleHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/vehicles"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetVehicleRouter(apiv1 fiber.Router, db *sql.DB) {
	vehicleRepo := adapters.NewVehicleRepositoryPostgres(db)

	createVehicleUC := vehicles.NewCreateVehicleUseCase(vehicleRepo)
	getVehicleUC := vehicles.NewGetVehicle(vehicleRepo)
	deleteVehicleUC := vehicles.NewDeleteVehicleUseCase(vehicleRepo)
	listVehiclesUC := vehicles.NewListVehicles(vehicleRepo)
	updateVehicleUC := vehicles.NewUpdateVehicleUseCase(vehicleRepo)
	listUnassignedVehiclesUC := vehicles.NewListUnassignedVehiclesUseCase(vehicleRepo)

	handler := vehicleHandler.NewHandlerVehicle(
		createVehicleUC,
		getVehicleUC,
		deleteVehicleUC,
		listVehiclesUC,
		updateVehicleUC,
		listUnassignedVehiclesUC,
		vehicleRepo,
		db,
	)

	adminOnly := middleware.RequireRoles("admin", "coord")
	vehiclesGroup := apiv1.Group("/vehicles", adminOnly)
	vehiclesGroup.Post("/", handler.CreateVehicle)
	vehiclesGroup.Get("/", handler.ListVehiclesSimple)
	vehiclesGroup.Get("/unassigned", handler.ListUnassignedVehicles)
	vehiclesGroup.Get("/:id", handler.GetVehicle)
	vehiclesGroup.Put("/:id", handler.UpdateVehicle)
	vehiclesGroup.Delete("/:id", handler.DeleteVehicle)
}

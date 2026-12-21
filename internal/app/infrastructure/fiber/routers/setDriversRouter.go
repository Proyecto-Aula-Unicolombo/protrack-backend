package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/users/drivers"
	"protrack-backend/internal/app/infrastructure/adapters"
	drivershandler "protrack-backend/internal/app/infrastructure/fiber/handlers/users/driversHandler"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetDriverRouter(apiv1 fiber.Router, db *sql.DB) {
	userRepo := adapters.NewUserRepositoryPostgres(db)
	driverRepo := adapters.NewDriverRepositoryAdapter(db)
	txProvider := adapters.NewSQLTxProvider(db)

	createDriverUC := drivers.NewCreateDriverUseCase(userRepo, driverRepo, txProvider)
	listDriverUC := drivers.NewListDriverUseCase(driverRepo, userRepo)
	getDriverByIdUC := drivers.NewGetByIdDriverUseCase(driverRepo)
	updateStatusDriverUC := drivers.NewUpdateStatusDriverUseCase(driverRepo)
	listDriverUnassignedUC := drivers.NewListDriverUnassignedUseCase(driverRepo)

	handler := drivershandler.NewHandlerDrivers(createDriverUC, listDriverUC, getDriverByIdUC, updateStatusDriverUC, listDriverUnassignedUC, driverRepo, db)

	adminOnly := middleware.RequireRoles("admin", "coord")
	driversGroup := apiv1.Group("/drivers")
	driversGroup.Post("/", adminOnly, handler.CreateDriver)
	driversGroup.Get("/", adminOnly, handler.ListDrivers)
	driversGroup.Get("/unassigned", adminOnly, handler.ListUnassignedDrivers)
	driversGroup.Get("/:id", middleware.RequireRoles("admin", "coord", "driver"), handler.GetDriverByID)
	driversGroup.Patch("/:id/status", adminOnly, handler.UpdateStatusDriver)
}

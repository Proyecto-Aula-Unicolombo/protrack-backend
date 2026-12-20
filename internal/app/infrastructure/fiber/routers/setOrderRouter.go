package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/orders"
	"protrack-backend/internal/app/infrastructure/adapters"
	orderHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/orders"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetOrderRouter(apiv1 fiber.Router, db *sql.DB) {
	orderRepo := adapters.NewOrderRepositoryPostgres(db)
	driverRepo := adapters.NewDriverRepositoryAdapter(db)
	vehicleRepo := adapters.NewVehicleRepositoryPostgres(db)
	packageRepo := adapters.NewPackageRepositoryPostgres(db)
	addressRepo := adapters.NewAddressPackageRepositoryPostgres(db)
	comercialRepo := adapters.NewComercialInformationRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)
	txProvider := adapters.NewSQLTxProvider(db)

	createOrderUC := orders.NewCreateOrderUseCase(orderRepo, driverRepo, vehicleRepo, packageRepo, txProvider)
	listOrdersUC := orders.NewListOrdersUseCase(orderRepo)
	getOrderUC := orders.NewGetOrderUseCase(orderRepo, packageRepo, addressRepo, comercialRepo, receiverRepo, driverRepo, vehicleRepo)
	assignOrderUC := orders.NewAssignOrderUseCase(orderRepo, driverRepo, vehicleRepo, txProvider)
	updateOrderStatusUC := orders.NewUpdateOrderStatusUseCase(orderRepo, db)
	deleteOrderUC := orders.NewDeleteOrderUseCase(orderRepo, packageRepo, txProvider)
	listOrdersByDriverUC := orders.NewListOrdersByDriverUseCase(orderRepo)
	listOrdersUnassignedUC := orders.NewListOrdersUnassignedUseCase(orderRepo)

	handler := orderHandler.NewOrderHandler(
		createOrderUC,
		listOrdersUC,
		getOrderUC,
		assignOrderUC,
		updateOrderStatusUC,
		deleteOrderUC,
		listOrdersByDriverUC,
		listOrdersUnassignedUC,
		db,
	)

	adminOnly := middleware.RequireRoles("admin", "coord")
	opsRoles := middleware.RequireRoles("admin", "coord", "driver")

	ordersGroup := apiv1.Group("/orders")
	ordersGroup.Post("/", adminOnly, handler.CreateOrder)
	ordersGroup.Get("/", adminOnly, handler.ListOrders)
	ordersGroup.Get("/unassigned", adminOnly, handler.ListOrdersUnassigned)
	ordersGroup.Get("/driver/:driverId", opsRoles, handler.ListOrdersByDriver)
	ordersGroup.Get("/:id", opsRoles, handler.GetOrder)
	ordersGroup.Put("/:id", adminOnly, handler.UpdateOrder)
	ordersGroup.Put("/:id/assign", adminOnly, handler.AssignOrder)
	ordersGroup.Put("/:id/status", opsRoles, handler.UpdateStatus)
	ordersGroup.Delete("/:id", adminOnly, handler.DeleteOrder)
}

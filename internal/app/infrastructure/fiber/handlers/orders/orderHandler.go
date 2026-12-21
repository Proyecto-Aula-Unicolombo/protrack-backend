package orders

import (
	"database/sql"
	"errors"
	"strconv"

	"protrack-backend/internal/app/application/orders"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"

	"github.com/gofiber/fiber/v3"
)

type CreateOrderRequest struct {
	Observation *string `json:"observation"`
	DriverID    *uint   `json:"driver_id"`
	VehicleID   *uint   `json:"vehicle_id"`
	PackageIDs  []uint  `json:"package_ids"`
	TypeService string  `json:"type_service"`
}

type UpdateOrderRequest struct {
	Observation *string `json:"observation"`
	TypeService *string `json:"type_service"`
}

type AssignOrderRequest struct {
	DriverID  uint `json:"driver_id"`
	VehicleID uint `json:"vehicle_id"`
}

type UpdateStatusRequest struct {
	Status      string  `json:"status"`
	Observation *string `json:"observation"`
}

type OrderHandler struct {
	createUC         *orders.CreateOrderUseCase
	listUC           *orders.ListOrdersUseCase
	getUC            *orders.GetOrderUseCase
	assignUC         *orders.AssignOrderUseCase
	updateStatusUC   *orders.UpdateOrderStatusUseCase
	deleteUC         *orders.DeleteOrderUseCase
	listByDriverUC   *orders.ListOrdersByDriverUseCase
	listUnassignedUC *orders.ListOrdersUnassignedUseCase
	db               *sql.DB
}

func NewOrderHandler(
	createUC *orders.CreateOrderUseCase,
	listUC *orders.ListOrdersUseCase,
	getUC *orders.GetOrderUseCase,
	assignUC *orders.AssignOrderUseCase,
	updateStatusUC *orders.UpdateOrderStatusUseCase,
	deleteUC *orders.DeleteOrderUseCase,
	listByDriverUC *orders.ListOrdersByDriverUseCase,
	listUnassignedUC *orders.ListOrdersUnassignedUseCase,
	db ...*sql.DB,
) *OrderHandler {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &OrderHandler{
		createUC:         createUC,
		listUC:           listUC,
		getUC:            getUC,
		assignUC:         assignUC,
		updateStatusUC:   updateStatusUC,
		deleteUC:         deleteUC,
		listByDriverUC:   listByDriverUC,
		listUnassignedUC: listUnassignedUC,
		db:               conn,
	}
}

func (h *OrderHandler) CreateOrder(ctx fiber.Ctx) error {
	var req CreateOrderRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Failed to parse request body",
		})
	}

	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant", "message": "Contexto de empresa inválido"})
	}

	output, err := h.createUC.Execute(middleware.RequestContext(ctx), orders.CreateOrderInput{
		TenantID:    tenantID,
		Observation: req.Observation,
		DriverID:    req.DriverID,
		VehicleID:   req.VehicleID,
		PackageIDs:  req.PackageIDs,
		TypeService: req.TypeService,
	})
	if err != nil {
		if errors.Is(err, orders.ErrDriverUnavailable) || errors.Is(err, orders.ErrVehicleUnavailable) || errors.Is(err, orders.ErrPackageNotAvailable) {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "resource_conflict",
				"message": err.Error(),
			})
		}
		return h.handleErrorCreate(ctx, err)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":   "Orden creada correctamente",
		"id":        output.ID,
		"status":    output.Status,
		"create_at": output.CreateAt,
	})
}

func (h *OrderHandler) ListOrders(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	typeService := ctx.Query("type_service")
	status := ctx.Query("status")
	orderIDStr := ctx.Query("order_id")
	var orderID uint
	if orderIDStr != "" {
		parsedID, err := strconv.ParseUint(orderIDStr, 10, 32)
		if err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":   "invalid_order_id",
				"message": "Order ID must be a valid number",
			})
		}
		orderID = uint(parsedID)
	}

	ordersList, total, err := h.listUC.Execute(middleware.RequestContext(ctx), orders.ListOrdersInput{
		Limit:       params.Limit,
		Offset:      params.Offset,
		TypeService: typeService,
		Status:      status,
		OrderID:     orderID,
	})
	if err != nil {
		return h.handleError(ctx, err)
	}
	if ordersList == nil {
		ordersList = ordersList[:0]
	}

	return ctx.JSON(utils.NewPaginationResponse(ordersList, int(total), params.Page, params.Limit))
}

func (h *OrderHandler) GetOrder(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_id",
			"message": "ID must be a valid number",
		})
	}

	order, err := h.getUC.Execute(middleware.RequestContext(ctx), uint(id))
	if err != nil {
		return h.handleError(ctx, err)
	}

	// RN-05: Conductores solo consultan sus propias órdenes asignadas
	if middleware.GetUserRole(ctx) == "driver" {
		did := middleware.GetDriverID(ctx)
		if did == nil || order.Driver == nil || order.Driver.ID != *did {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "forbidden",
				"message": "No tienes permisos para ver esta orden",
			})
		}
	}

	return ctx.JSON(order)
}

// UpdateOrder implements CU16 (edit service type & observation on non-terminal orders).
func (h *OrderHandler) UpdateOrder(ctx fiber.Ctx) error {
	if h.db == nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_unavailable"})
	}
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id", "message": "ID inválido"})
	}

	var req UpdateOrderRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	tid, isGlobal := middleware.FilterTenantID(ctx)
	var currentStatus string
	var orderTenantID uint
	if err := h.db.QueryRow(`
		SELECT status, tenant_id FROM orders
		WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)
	`, id, isGlobal, tid).Scan(&currentStatus, &orderTenantID); err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
	}
	if states.IsOrderTerminal(currentStatus) {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error":   "order_immutable",
			"message": "No se puede editar una orden entregada o cancelada",
		})
	}

	var normalizedService *string
	if req.TypeService != nil && *req.TypeService != "" {
		ns, ok := states.NormalizeServiceType(*req.TypeService)
		if !ok {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":   "invalid_type_service",
				"message": "Tipo de servicio inválido (Estándar, Express, Premium)",
			})
		}
		normalizedService = &ns
	}

	_, err = h.db.Exec(`
		UPDATE orders
		SET typeservice = COALESCE($1, typeservice),
		    observation = COALESCE($2, observation)
		WHERE id = $3 AND tenant_id = $4
	`, normalizedService, req.Observation, id, orderTenantID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_failed"})
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{"message": "Orden actualizada correctamente"})
}

func (h *OrderHandler) AssignOrder(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_id",
			"message": "ID must be a valid number",
		})
	}

	var req AssignOrderRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Failed to parse request body",
		})
	}

	if err := h.assignUC.Execute(middleware.RequestContext(ctx), orders.AssignOrderInput{
		OrderID:   uint(id),
		DriverID:  req.DriverID,
		VehicleID: req.VehicleID,
	}); err != nil {
		if errors.Is(err, orders.ErrDriverUnavailable) || errors.Is(err, orders.ErrVehicleUnavailable) || errors.Is(err, orders.ErrOrderCannotBeReassigned) {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "assignment_conflict",
				"message": err.Error(),
			})
		}
		return h.handleError(ctx, err)
	}

	return ctx.JSON(fiber.Map{"message": "Orden asignada correctamente"})
}

func (h *OrderHandler) UpdateStatus(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_id",
			"message": "ID must be a valid number",
		})
	}

	// Tenant & driver ownership check
	if h.db != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		var ownerDriver sql.NullInt64
		if err := h.db.QueryRow(`
			SELECT iddriver FROM orders
			WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)
		`, id, isGlobal, tid).Scan(&ownerDriver); err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !ownerDriver.Valid || uint(ownerDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error":   "forbidden",
					"message": "Solo puedes actualizar el estado de tus propias órdenes",
				})
			}
		}
	}

	var req UpdateStatusRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Failed to parse request body",
		})
	}

	if err := h.updateStatusUC.Execute(middleware.RequestContext(ctx), orders.UpdateOrderStatusInput{
		OrderID:     uint(id),
		Status:      req.Status,
		Observation: req.Observation,
	}); err != nil {
		if errors.Is(err, orders.ErrInvalidTransition) || errors.Is(err, orders.ErrInvalidStatus) {
			return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
				"error":   "invalid_status_transition",
				"message": err.Error(),
			})
		}
		return h.handleError(ctx, err)
	}

	return ctx.JSON(fiber.Map{"message": "Estado de orden actualizado correctamente"})
}

func (h *OrderHandler) DeleteOrder(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_id",
			"message": "ID must be a valid number",
		})
	}

	if err := h.deleteUC.Execute(middleware.RequestContext(ctx), uint(id)); err != nil {
		if errors.Is(err, orders.ErrCannotDeleteOrder) {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "cannot_delete_order",
				"message": err.Error(),
			})
		}
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{"message": "Orden eliminada correctamente"})
}

func (h *OrderHandler) ListOrdersByDriver(ctx fiber.Ctx) error {
	driverID, err := strconv.ParseUint(ctx.Params("driverId"), 10, 32)
	if err != nil || driverID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_driver_id",
			"message": "Driver ID must be a valid number",
		})
	}

	// RN-05: Un conductor solo puede listar sus propias órdenes
	if middleware.GetUserRole(ctx) == "driver" {
		did := middleware.GetDriverID(ctx)
		if did == nil || *did != uint(driverID) {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "forbidden",
				"message": "Solo puedes consultar tus propias órdenes asignadas",
			})
		}
	}

	params := utils.GetPaginationParams(ctx)
	ordersList, total, err := h.listByDriverUC.Execute(middleware.RequestContext(ctx), orders.ListOrdersByDriverInput{
		DriverID: uint(driverID),
		Limit:    params.Limit,
		Offset:   params.Offset,
	})
	if err != nil {
		return h.handleError(ctx, err)
	}
	if ordersList == nil {
		ordersList = ordersList[:0]
	}

	return ctx.JSON(utils.NewPaginationResponse(ordersList, int(total), params.Page, params.Limit))
}

func (h *OrderHandler) ListOrdersUnassigned(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	idStr := ctx.Query("order_id")
	var id uint64
	if idStr != "" {
		parsed, err := strconv.ParseUint(idStr, 10, 32)
		if err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":   "invalid_id",
				"message": "ID must be a valid number",
			})
		}
		id = parsed
	}

	ordersList, total, err := h.listUnassignedUC.Execute(middleware.RequestContext(ctx), orders.ListOrdersUnassignedInput{
		Limit:  params.Limit,
		Offset: params.Offset,
		ID:     uint(id),
	})
	if err != nil {
		return h.handleError(ctx, err)
	}
	if ordersList == nil {
		ordersList = []orders.ListOrdersUnassignedOutput{}
	}

	// True pending count scoped to tenant (or global for superadmin)
	if h.db != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		var realTotal int64
		if err := h.db.QueryRow(`SELECT COUNT(*) FROM orders WHERE status = 'pendiente' AND ($1::boolean = true OR tenant_id = $2)`, isGlobal, tid).Scan(&realTotal); err == nil {
			total = realTotal
		}
	}

	return ctx.JSON(utils.NewPaginationResponse(ordersList, int(total), params.Page, params.Limit))
}

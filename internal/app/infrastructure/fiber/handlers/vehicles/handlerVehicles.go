package vehicles

import (
	"database/sql"
	"errors"
	"protrack-backend/internal/app/application/vehicles"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type CreateVehicleRequest struct {
	Plate       string `json:"plate"`
	Brand       string `json:"brand"`
	Model       string `json:"model"`
	Color       string `json:"color"`
	VehicleType string `json:"vehicle_type"`
}

type UpdateVehicleRequest struct {
	Plate            string `json:"plate"`
	Brand            string `json:"brand"`
	Model            string `json:"model"`
	Color            string `json:"color"`
	VehicleType      string `json:"vehicle_type"`
	VehicleTypeCamel string `json:"vehicleType"`
}

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type HandlerVehicle struct {
	createVehicleUseCase          *vehicles.CreateVehicleUseCase
	getVehicleUseCase             *vehicles.GetVehicle
	deleteVehicleUseCase          *vehicles.DeleteVehicleUseCase
	listVehiclesUseCase           *vehicles.ListVehicles
	updateVehicleUseCase          *vehicles.UpdateVehicleUseCase
	listUnassignedVehiclesUseCase *vehicles.ListUnassignedVehiclesUseCase
	vehicleRepo                   *adapters.VehicleRepositoryPostgres
	db                            *sql.DB
}

func NewHandlerVehicle(
	createVehicleUseCase *vehicles.CreateVehicleUseCase,
	getVehicleUseCase *vehicles.GetVehicle,
	deleteVehicleUseCase *vehicles.DeleteVehicleUseCase,
	listVehiclesUseCase *vehicles.ListVehicles,
	updateVehicleUseCase *vehicles.UpdateVehicleUseCase,
	listUnassignedVehiclesUseCase *vehicles.ListUnassignedVehiclesUseCase,
	extra ...interface{},
) *HandlerVehicle {
	h := &HandlerVehicle{
		createVehicleUseCase:          createVehicleUseCase,
		getVehicleUseCase:             getVehicleUseCase,
		deleteVehicleUseCase:          deleteVehicleUseCase,
		listVehiclesUseCase:           listVehiclesUseCase,
		updateVehicleUseCase:          updateVehicleUseCase,
		listUnassignedVehiclesUseCase: listUnassignedVehiclesUseCase,
	}
	for _, dep := range extra {
		switch d := dep.(type) {
		case *adapters.VehicleRepositoryPostgres:
			h.vehicleRepo = d
		case *sql.DB:
			h.db = d
		}
	}
	return h
}

func (h *HandlerVehicle) checkVehicleTenant(ctx fiber.Ctx, id uint) (bool, error) {
	if h.db == nil {
		return true, nil
	}
	var targetTenant uint
	if err := h.db.QueryRow(`SELECT tenant_id FROM vehicles WHERE id = $1`, id).Scan(&targetTenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, vehicles.ErrVehicleNotFound
		}
		return false, err
	}
	return middleware.GetScope(ctx).CanAccessTenant(targetTenant), nil
}

func (h *HandlerVehicle) CreateVehicle(ctx fiber.Ctx) error {
	var req CreateVehicleRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "invalid request body",
		})
	}

	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
			Error:   "missing_tenant",
			Message: "Contexto de empresa inválido",
		})
	}

	input := vehicles.CreateVehicleInput{
		TenantID:    tenantID,
		Plate:       req.Plate,
		Brand:       req.Brand,
		Model:       req.Model,
		Color:       req.Color,
		VehicleType: req.VehicleType,
	}

	if err := h.createVehicleUseCase.Execute(middleware.RequestContext(ctx), input); err != nil {
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "vehicle created successfully",
	})
}

func (h *HandlerVehicle) GetVehicle(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	vehicle, err := h.getVehicleUseCase.Execute(middleware.RequestContext(ctx), uint(id))
	if err != nil {
		return h.handleGetVehicleError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(vehicle)
}

func (h *HandlerVehicle) DeleteVehicle(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	allowed, err := h.checkVehicleTenant(ctx, uint(id))
	if err != nil {
		return h.handleDeleteVehicleError(ctx, err)
	}
	if !allowed {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
			Error:   "vehicle_not_found",
			Message: "Vehículo no registrado",
		})
	}

	if err := h.deleteVehicleUseCase.Execute(middleware.RequestContext(ctx), uint(id)); err != nil {
		return h.handleDeleteVehicleError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Vehículo eliminado correctamente",
	})
}

func (h *HandlerVehicle) ListVehiclesSimple(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	plateBrandOrModel := ctx.Query("plate_brand_or_model")
	vehicleType := ctx.Query("vehicle_type")

	if h.vehicleRepo != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		list, err := h.vehicleRepo.ListVehiclesScoped(tid, isGlobal, params.Limit, params.Offset, plateBrandOrModel, vehicleType)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al listar vehículos",
			})
		}
		total, err := h.vehicleRepo.CountVehiclesScoped(tid, isGlobal, plateBrandOrModel, vehicleType)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al contar vehículos",
			})
		}
		out := make([]fiber.Map, 0, len(list))
		for _, v := range list {
			out = append(out, fiber.Map{
				"id":                  v.ID,
				"tenant_id":           v.TenantID,
				"plate":               v.Plate,
				"brand":               v.Brand,
				"model":               v.Model,
				"color":               v.Color,
				"vehicle_type":        v.VehicleType,
				"driver_name":         v.AssignedDriverName,
				"driver_last_name":    v.AssignedDriverLastName,
			})
		}
		return ctx.Status(fiber.StatusOK).JSON(utils.NewPaginationResponse(out, int(total), params.Page, params.Limit))
	}

	vehiclesOutputs, total, err := h.listVehiclesUseCase.Execute(vehicles.ListVehiclesInput{
		Limit:             params.Limit,
		Offset:            params.Offset,
		PlateBrandOrModel: plateBrandOrModel,
		VehicleType:       vehicleType,
	})
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar vehículos",
		})
	}
	if vehiclesOutputs == nil {
		vehiclesOutputs = []*vehicles.ListVehiclesOutput{}
	}
	return ctx.Status(fiber.StatusOK).JSON(utils.NewPaginationResponse(vehiclesOutputs, int(total), params.Page, params.Limit))
}

func (h *HandlerVehicle) handleDeleteVehicleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, vehicles.ErrVehicleNotFoundDelete), errors.Is(err, vehicles.ErrVehicleNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "vehicle_not_found", Message: "Vehículo no registrado"})
	case errors.Is(err, vehicles.ErrVehicleHasActiveOrders):
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{Error: "vehicle_is_active_in_order", Message: "El vehículo tiene órdenes activas y no puede ser eliminado"})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_error", Message: "Error al eliminar vehículo"})
	}
}

func (h *HandlerVehicle) handleGetVehicleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, vehicles.ErrVehicleNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "vehicle_not_found", Message: "Vehículo no registrado"})
	case errors.Is(err, vehicles.ErrInvalidID):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "invalid_id", Message: "ID inválido"})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_error", Message: "Error al consultar vehículo"})
	}
}

func (h *HandlerVehicle) UpdateVehicle(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	allowed, err := h.checkVehicleTenant(ctx, uint(id))
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "vehicle_not_found", Message: "Vehículo no registrado"})
	}
	if !allowed {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "vehicle_not_found", Message: "Vehículo no registrado"})
	}

	var req UpdateVehicleRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "Cuerpo de petición inválido",
		})
	}

	vType := req.VehicleType
	if vType == "" {
		vType = req.VehicleTypeCamel
	}
	input := vehicles.UpdateVehicleInput{
		ID:          uint(id),
		Plate:       req.Plate,
		Brand:       req.Brand,
		Model:       req.Model,
		Color:       req.Color,
		VehicleType: vType,
	}

	if err := h.updateVehicleUseCase.Execute(middleware.RequestContext(ctx), input); err != nil {
		if errors.Is(err, vehicles.ErrVehicleInActiveOrder) {
			return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{Error: "vehicle_in_active_order", Message: err.Error()})
		}
		if errors.Is(err, vehicles.ErrVehicleNotFound) {
			return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "vehicle_not_found", Message: "Vehículo no registrado"})
		}
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "update_failed", Message: "No se pudo actualizar el vehículo"})
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Vehículo actualizado correctamente",
	})
}

func (h *HandlerVehicle) ListUnassignedVehicles(ctx fiber.Ctx) error {
	if h.vehicleRepo != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		list, err := h.vehicleRepo.ListVehiclesUnassignedScoped(tid, isGlobal)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al listar vehículos no asignados",
			})
		}
		out := make([]fiber.Map, 0, len(list))
		for _, v := range list {
			out = append(out, fiber.Map{
				"id":           v.ID,
				"tenant_id":    v.TenantID,
				"plate":        v.Plate,
				"brand":        v.Brand,
				"model":        v.Model,
				"vehicle_type": v.VehicleType,
			})
		}
		return ctx.Status(fiber.StatusOK).JSON(out)
	}

	vehiclesOutputs, err := h.listUnassignedVehiclesUseCase.Execute()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar vehículos no asignados",
		})
	}
	if vehiclesOutputs == nil {
		vehiclesOutputs = []*vehicles.ListUnassignedVehiclesOutput{}
	}
	return ctx.Status(fiber.StatusOK).JSON(vehiclesOutputs)
}

func (h *HandlerVehicle) handleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, vehicles.ErrInvalidInput):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "invalid_input", Message: err.Error()})
	case errors.Is(err, adapters.ErrVehicleAlreadyExists):
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{Error: "vehicle_already_exists", Message: "A vehicle with this plate already exists"})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_server_error", Message: "Could not create vehicle"})
	}
}

package drivershandler

import (
	"errors"
	"protrack-backend/internal/app/application/users/drivers"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type CreateDriverRequest struct {
	Name        string `json:"name"`
	LastName    string `json:"last_name"`
	Email       string `json:"email"`
	Password    string `json:"password,omitempty"`
	PhoneNumber string `json:"phone_number"`
	NumLicence  string `json:"num_licence"`
}

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type HandlerDrivers struct {
	createDriverUseCase         *drivers.CreateDriverUseCase
	ListDriversUseCase          *drivers.ListDriverUseCase
	GetDriverByIdUseCase        *drivers.GetDriversByIdUseCase
	UpdateStatusDriverUseCase   *drivers.UpdateStatusDriverUseCase
	listDriverUnassignedUseCase *drivers.ListDriverUnassignedUseCase
}

func NewHandlerDrivers(
	createDriverUseCase *drivers.CreateDriverUseCase,
	listDriversUseCase *drivers.ListDriverUseCase,
	getDriverByIdUseCase *drivers.GetDriversByIdUseCase,
	updateStatusDriverUseCase *drivers.UpdateStatusDriverUseCase,
	listDriverUnassignedUseCase *drivers.ListDriverUnassignedUseCase,
) *HandlerDrivers {
	return &HandlerDrivers{
		createDriverUseCase:         createDriverUseCase,
		ListDriversUseCase:          listDriversUseCase,
		GetDriverByIdUseCase:        getDriverByIdUseCase,
		UpdateStatusDriverUseCase:   updateStatusDriverUseCase,
		listDriverUnassignedUseCase: listDriverUnassignedUseCase,
	}
}

func (h *HandlerDrivers) CreateDriver(ctx fiber.Ctx) error {
	var req CreateDriverRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "bad_request",
			Message: "Cuerpo de petición inválido",
		})
	}

	out, err := h.createDriverUseCase.Execute(ctx.Context(), drivers.CreateDriverInput{
		Name:       req.Name,
		LastName:   req.LastName,
		Email:      req.Email,
		Password:   req.Password,
		Phone:      req.PhoneNumber,
		NumLicence: req.NumLicence,
	})
	if err != nil {
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":            "Conductor creado correctamente",
		"user_id":            out.UserID,
		"email":              out.Email,
		"temporary_password": out.TemporaryPassword,
	})
}

func (h *HandlerDrivers) ListDrivers(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	nameORLastName := ctx.Query("name_or_lastname")

	driversOutput, total, err := h.ListDriversUseCase.Execute(drivers.ListDriverInput{
		Limit:          params.Limit,
		Offset:         params.Offset,
		NameOrLastName: nameORLastName,
	})
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar conductores",
		})
	}

	if driversOutput == nil {
		driversOutput = []*drivers.ListDriverOutput{}
	}

	return ctx.JSON(utils.NewPaginationResponse(driversOutput, int(total), params.Page, params.Limit))
}

func (h *HandlerDrivers) GetDriverByID(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número entero positivo",
		})
	}

	// RN-05: Un conductor solo puede consultar su propio perfil de conductor
	role := middleware.GetUserRole(ctx)
	if role == "driver" {
		did := middleware.GetDriverID(ctx)
		if did == nil || *did != uint(id) {
			return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
				Error:   "forbidden",
				Message: "Solo puedes consultar tu propio perfil de conductor",
			})
		}
	}

	driverOutput, err := h.GetDriverByIdUseCase.Execute(ctx.Context(), uint(id))
	if err != nil {
		if errors.Is(err, drivers.ErrNotFound) {
			return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
				Error:   "not_found",
				Message: "Conductor no encontrado",
			})
		}
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_server_error",
			Message: "No se pudo consultar el conductor",
		})
	}

	return ctx.Status(fiber.StatusOK).JSON(driverOutput)
}

func (h *HandlerDrivers) UpdateStatusDriver(ctx fiber.Ctx) error {
	var req struct {
		IsActive bool `json:"is_active"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "Cuerpo de petición inválido",
		})
	}

	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número entero positivo",
		})
	}

	if err := h.UpdateStatusDriverUseCase.Execute(uint(id), req.IsActive); err != nil {
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message":   "Estado del conductor actualizado correctamente",
		"is_active": req.IsActive,
	})
}

func (h *HandlerDrivers) ListUnassignedDrivers(ctx fiber.Ctx) error {
	driversOutput, err := h.listDriverUnassignedUseCase.Execute()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar conductores disponibles",
		})
	}
	if driversOutput == nil {
		driversOutput = []*drivers.ListDriverUnassignedOutput{}
	}
	return ctx.Status(fiber.StatusOK).JSON(driversOutput)
}

func (h *HandlerDrivers) handleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, drivers.ErrInvalidInput):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_input",
			Message: err.Error(),
		})
	case errors.Is(err, drivers.ErrUserAlreadyExists):
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{
			Error:   "user_already_exists",
			Message: "Ya existe un usuario con este correo electrónico",
		})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_server_error",
			Message: "No se pudo procesar la operación del conductor",
		})
	}
}

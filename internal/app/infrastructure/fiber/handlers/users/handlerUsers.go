package users

import (
	"errors"
	"protrack-backend/internal/app/application/users"
	"protrack-backend/internal/app/application/users/drivers"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type UpdateUserRequest struct {
	Name        string `json:"name"`
	LastName    string `json:"last_name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Role        string `json:"role"`
	PhoneNumber string `json:"phone_number"`
	NumLicence  string `json:"num_licence"`
}

type CreateUserRequest struct {
	Name        string `json:"name"`
	LastName    string `json:"last_name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Role        string `json:"role"`
	PhoneNumber string `json:"phone_number"`
	NumLicence  string `json:"num_licence"`
}

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type HandlerUser struct {
	createUserUseCase    *users.CreateUserUseCase
	getUserUseCase       *users.GetUser
	deleteUserUseCase    *users.DeleteUserUseCase
	listUsersUseCase     *users.ListUsers
	listUsersPaginatedUC *users.ListUsersUseCase
	updateUserUseCase    *users.UpdateUserUseCase
}

func NewHandlerUser(
	createUserUseCase *users.CreateUserUseCase,
	getUserUseCase *users.GetUser,
	deleteUserUseCase *users.DeleteUserUseCase,
	listUsersUseCase *users.ListUsers,
	listUsersPaginatedUC *users.ListUsersUseCase,
	updateUserUseCase *users.UpdateUserUseCase,
) *HandlerUser {
	return &HandlerUser{
		createUserUseCase:    createUserUseCase,
		getUserUseCase:       getUserUseCase,
		deleteUserUseCase:    deleteUserUseCase,
		listUsersUseCase:     listUsersUseCase,
		listUsersPaginatedUC: listUsersPaginatedUC,
		updateUserUseCase:    updateUserUseCase,
	}
}

func (h *HandlerUser) CreateUser(ctx fiber.Ctx) error {
	var req CreateUserRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "invalid request body",
		})
	}

	callerRole := middleware.GetUserRole(ctx)
	if (req.Role == "admin" || req.Role == "superadmin") && callerRole != "admin" && callerRole != "superadmin" {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo un administrador puede crear cuentas de administrador",
		})
	}

	input := users.CreateUserInput{
		Name:        req.Name,
		LastName:    req.LastName,
		Email:       req.Email,
		Password:    req.Password,
		Role:        req.Role,
		PhoneNumber: req.PhoneNumber,
		NumLicence:  req.NumLicence,
	}

	if err := h.createUserUseCase.Execute(ctx, input); err != nil {
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{"message": "Usuario creado correctamente"})
}

func (h *HandlerUser) GetUser(ctx fiber.Ctx) error {
	idParam := ctx.Params("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	// RN-05: Conductores y remitentes solo consultan su propio perfil
	callerRole := middleware.GetUserRole(ctx)
	callerID := middleware.GetUserID(ctx)
	if callerRole != "admin" && callerRole != "superadmin" && callerRole != "coord" && uint(id) != callerID {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo puedes consultar tu propio perfil",
		})
	}

	user, err := h.getUserUseCase.Execute(uint(id))
	if err != nil {
		return h.handleGetUserError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(user)
}

func (h *HandlerUser) UpdateUser(ctx fiber.Ctx) error {
	idParam := ctx.Params("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	callerRole := middleware.GetUserRole(ctx)
	callerID := middleware.GetUserID(ctx)
	isPrivileged := callerRole == "admin" || callerRole == "superadmin" || callerRole == "coord"
	if !isPrivileged && uint(id) != callerID {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo puedes actualizar tu propio perfil",
		})
	}

	var req UpdateUserRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "Cuerpo de petición inválido",
		})
	}

	// Prevent self-escalation of role
	roleToSet := req.Role
	if !isPrivileged {
		roleToSet = ""
	} else if (roleToSet == "admin" || roleToSet == "superadmin") && callerRole != "admin" && callerRole != "superadmin" {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo un administrador puede asignar rol administrador",
		})
	}

	input := users.UpdateUserInput{
		ID:       uint(id),
		Name:     req.Name,
		LastName: req.LastName,
		Email:    req.Email,
		Password: req.Password,
		Role:     roleToSet,
		Driver: drivers.DriverUpdateDTO{
			PhoneNumber: req.PhoneNumber,
			LicenseNo:   req.NumLicence,
		},
	}

	if err := h.updateUserUseCase.Execute(ctx, input); err != nil {
		return h.handleError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Usuario actualizado correctamente",
	})
}

func (h *HandlerUser) DeleteUser(ctx fiber.Ctx) error {
	idParam := ctx.Params("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_id",
			Message: "El ID debe ser un número válido",
		})
	}

	if uint(id) == middleware.GetUserID(ctx) {
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{
			Error:   "cannot_delete_self",
			Message: "No puedes eliminar tu propia cuenta",
		})
	}

	if err := h.deleteUserUseCase.Execute(ctx, uint(id)); err != nil {
		return h.handleDeleteUserError(ctx, err)
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Usuario eliminado correctamente",
	})
}

func (h *HandlerUser) ListUsersSimple(ctx fiber.Ctx) error {
	usersList, err := h.listUsersUseCase.Execute()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar usuarios",
		})
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"data":  usersList,
		"total": len(usersList),
	})
}

func (h *HandlerUser) ListUsersPaginated(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	nameOrLastname := ctx.Query("name_or_last_name")
	role := ctx.Query("role")

	usersOutputs, total, err := h.listUsersPaginatedUC.Execute(users.ListUserInput{
		Limit:          params.Limit,
		Offset:         params.Offset,
		NameOrLastname: nameOrLastname,
		Role:           role,
	})
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
			Error:   "internal_error",
			Message: "Error al listar usuarios",
		})
	}
	if usersOutputs == nil {
		usersOutputs = []*users.ListUserOutput{}
	}

	return ctx.JSON(utils.NewPaginationResponse(usersOutputs, int(total), params.Page, params.Limit))
}

func (h *HandlerUser) handleGetUserError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, users.ErrUserNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "user_not_found", Message: "Usuario no registrado"})
	case errors.Is(err, users.ErrInvalidID):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "invalid_id", Message: "ID inválido"})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_error", Message: "Error al consultar usuario"})
	}
}

func (h *HandlerUser) handleDeleteUserError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, users.ErrUserNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "user_not_found", Message: "Usuario no registrado"})
	case errors.Is(err, users.ErrUserHasActiveOrders):
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{Error: "user_has_active_orders", Message: err.Error()})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_error", Message: "Error al eliminar usuario"})
	}
}

func (h *HandlerUser) handleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, users.ErrUserNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{Error: "user_not_found", Message: "Usuario no registrado"})
	case errors.Is(err, users.ErrInvalidInput), errors.Is(err, users.ErrInvalidID):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "invalid_input", Message: err.Error()})
	case errors.Is(err, users.ErrPasswordTooShort):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "password_too_short", Message: err.Error()})
	case errors.Is(err, users.ErrInvalidRole):
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{Error: "invalid_role", Message: err.Error()})
	case errors.Is(err, users.ErrUserAlreadyExists):
		return ctx.Status(fiber.StatusConflict).JSON(ErrorResponse{Error: "user_already_exists", Message: "Ya existe un usuario con este correo electrónico"})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{Error: "internal_server_error", Message: "No se pudo procesar la operación de usuario"})
	}
}

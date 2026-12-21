package users

import (
	"database/sql"
	"errors"
	"protrack-backend/internal/app/application/users"
	"protrack-backend/internal/app/application/users/drivers"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/saas"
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
	IsActive    *bool  `json:"is_active,omitempty"`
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
	userRepo             *adapters.UserRepositoryPostgres
	db                   *sql.DB
}

func NewHandlerUser(
	createUserUseCase *users.CreateUserUseCase,
	getUserUseCase *users.GetUser,
	deleteUserUseCase *users.DeleteUserUseCase,
	listUsersUseCase *users.ListUsers,
	listUsersPaginatedUC *users.ListUsersUseCase,
	updateUserUseCase *users.UpdateUserUseCase,
	extra ...interface{},
) *HandlerUser {
	h := &HandlerUser{
		createUserUseCase:    createUserUseCase,
		getUserUseCase:       getUserUseCase,
		deleteUserUseCase:    deleteUserUseCase,
		listUsersUseCase:     listUsersUseCase,
		listUsersPaginatedUC: listUsersPaginatedUC,
		updateUserUseCase:    updateUserUseCase,
	}
	for _, dep := range extra {
		switch d := dep.(type) {
		case *adapters.UserRepositoryPostgres:
			h.userRepo = d
		case *sql.DB:
			h.db = d
		}
	}
	return h
}

func (h *HandlerUser) checkUserTenant(ctx fiber.Ctx, userID uint) (bool, error) {
	if h.db == nil {
		return true, nil
	}
	var targetTenant uint
	if err := h.db.QueryRow(`SELECT tenant_id FROM users WHERE id = $1`, userID).Scan(&targetTenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, users.ErrUserNotFound
		}
		return false, err
	}
	return middleware.GetScope(ctx).CanAccessTenant(targetTenant), nil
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
	if req.Role == "superadmin" && callerRole != "superadmin" {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo el superadmin puede crear otro superadmin",
		})
	}

	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(ErrorResponse{
			Error:   "missing_tenant",
			Message: "Contexto de empresa inválido",
		})
	}

	if req.Role == "driver" && h.db != nil {
		if err := saas.NewQuotaService(h.db).CheckDriverQuota(ctx.Context(), tenantID); err != nil {
			return ctx.Status(fiber.StatusPaymentRequired).JSON(ErrorResponse{
				Error:   "quota_exceeded",
				Message: err.Error(),
			})
		}
	}

	input := users.CreateUserInput{
		TenantID:    tenantID,
		Name:        req.Name,
		LastName:    req.LastName,
		Email:       req.Email,
		Password:    req.Password,
		Role:        req.Role,
		PhoneNumber: req.PhoneNumber,
		NumLicence:  req.NumLicence,
	}

	if err := h.createUserUseCase.Execute(middleware.RequestContext(ctx), input); err != nil {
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

	callerRole := middleware.GetUserRole(ctx)
	callerID := middleware.GetUserID(ctx)
	if callerRole != "admin" && callerRole != "superadmin" && callerRole != "coord" && uint(id) != callerID {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo puedes consultar tu propio perfil",
		})
	}

	allowed, err := h.checkUserTenant(ctx, uint(id))
	if err != nil {
		return h.handleGetUserError(ctx, err)
	}
	if !allowed {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
			Error:   "user_not_found",
			Message: "Usuario no registrado",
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

	allowed, err := h.checkUserTenant(ctx, uint(id))
	if err != nil {
		return h.handleError(ctx, err)
	}
	if !allowed {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
			Error:   "user_not_found",
			Message: "Usuario no registrado",
		})
	}

	var req UpdateUserRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error:   "invalid_request",
			Message: "Cuerpo de petición inválido",
		})
	}

	// Prevent self-escalation of role (and prevent non-superadmin modifying a superadmin)
	roleToSet := req.Role
	if !isPrivileged {
		roleToSet = ""
	} else if (roleToSet == "admin" || roleToSet == "superadmin") && callerRole != "admin" && callerRole != "superadmin" {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo un administrador puede asignar rol administrador",
		})
	} else if roleToSet == "superadmin" && callerRole != "superadmin" {
		return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
			Error:   "forbidden",
			Message: "Solo superadmin puede asignar rol superadmin",
		})
	}

	if h.db != nil && callerRole != "superadmin" {
		var targetRole string
		_ = h.db.QueryRow(`SELECT role FROM users WHERE id = $1`, id).Scan(&targetRole)
		if targetRole == "superadmin" {
			return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
				Error:   "forbidden",
				Message: "No puedes modificar una cuenta superadmin",
			})
		}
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

	if err := h.updateUserUseCase.Execute(middleware.RequestContext(ctx), input); err != nil {
		return h.handleError(ctx, err)
	}

	if req.IsActive != nil && isPrivileged && h.db != nil {
		_, _ = h.db.Exec(`UPDATE users SET is_active = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`, *req.IsActive, id)
		if !*req.IsActive {
			_, _ = h.db.Exec(`UPDATE refresh_tokens SET revoked_at = CURRENT_TIMESTAMP WHERE user_id = $1 AND revoked_at IS NULL`, id)
		}
	}
	middleware.InvalidateUserAuthCache(uint(id))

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

	allowed, err := h.checkUserTenant(ctx, uint(id))
	if err != nil {
		return h.handleDeleteUserError(ctx, err)
	}
	if !allowed {
		return ctx.Status(fiber.StatusNotFound).JSON(ErrorResponse{
			Error:   "user_not_found",
			Message: "Usuario no registrado",
		})
	}

	if h.db != nil && !middleware.IsSuperAdmin(ctx) {
		var targetRole string
		_ = h.db.QueryRow(`SELECT role FROM users WHERE id = $1`, id).Scan(&targetRole)
		if targetRole == "superadmin" {
			return ctx.Status(fiber.StatusForbidden).JSON(ErrorResponse{
				Error:   "forbidden",
				Message: "No puedes eliminar una cuenta superadmin",
			})
		}
	}

	if err := h.deleteUserUseCase.Execute(middleware.RequestContext(ctx), uint(id)); err != nil {
		return h.handleDeleteUserError(ctx, err)
	}
	middleware.InvalidateUserAuthCache(uint(id))

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Usuario eliminado correctamente",
	})
}

func (h *HandlerUser) ListUsersSimple(ctx fiber.Ctx) error {
	if h.userRepo != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		list, err := h.userRepo.GetAllUsersScoped(tid, isGlobal)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al listar usuarios",
			})
		}
		out := make([]fiber.Map, 0, len(list))
		for _, u := range list {
			out = append(out, fiber.Map{
				"id":        u.ID,
				"tenant_id": u.TenantID,
				"name":      u.Name,
				"last_name": u.LastName,
				"email":     u.Email,
				"role":      u.Role,
				"is_active": u.IsActive,
			})
		}
		return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
			"data":  out,
			"total": len(out),
		})
	}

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

	if h.userRepo != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		list, err := h.userRepo.ListUsersScoped(tid, isGlobal, params.Limit, params.Offset, nameOrLastname, role)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al listar usuarios",
			})
		}
		total, err := h.userRepo.CountUsersScoped(tid, isGlobal, nameOrLastname, role)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(ErrorResponse{
				Error:   "internal_error",
				Message: "Error al contar usuarios",
			})
		}
		out := make([]fiber.Map, 0, len(list))
		for _, u := range list {
			out = append(out, fiber.Map{
				"id":        u.ID,
				"tenant_id": u.TenantID,
				"name":      u.Name,
				"last_name": u.LastName,
				"email":     u.Email,
				"role":      u.Role,
				"is_active": u.IsActive,
			})
		}
		return ctx.JSON(utils.NewPaginationResponse(out, int(total), params.Page, params.Limit))
	}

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

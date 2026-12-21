package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/users"
	"protrack-backend/internal/app/infrastructure/adapters"
	userHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/users"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetUserRouter(apiv1 fiber.Router, db *sql.DB, jwtService *auth.JWTService) {
	userRepo := adapters.NewUserRepositoryPostgres(db)
	driverRepo := adapters.NewDriverRepositoryAdapter(db)
	txProvider := adapters.NewSQLTxProvider(db)

	createUserUC := users.NewCreateUserUseCase(userRepo, driverRepo, txProvider)
	getUserUC := users.NewGetUser(userRepo, driverRepo)
	deleteUserUC := users.NewDeleteUserUseCase(userRepo, driverRepo, txProvider, db)
	listUsersUC := users.NewListUsers(userRepo)
	listUsersPaginatedUC := users.NewListUsersUseCase(userRepo)
	updateUserUC := users.NewUpdateUserUseCase(userRepo, driverRepo, txProvider)

	handler := userHandler.NewHandlerUser(
		createUserUC,
		getUserUC,
		deleteUserUC,
		listUsersUC,
		listUsersPaginatedUC,
		updateUserUC,
		userRepo,
		db,
	)

	// ALL user endpoints require JWT authentication + DB active/tenant check (RN-04, RN-05)
	protected := apiv1.Group("/users", middleware.JWTAuthWithDB(jwtService, db))
	adminOnly := middleware.RequireRoles("admin", "coord")

	protected.Post("/", adminOnly, handler.CreateUser)
	protected.Get("/", adminOnly, handler.ListUsersPaginated)
	protected.Get("/all", adminOnly, handler.ListUsersSimple)
	protected.Get("/:id", handler.GetUser)    // self-only check for driver/sender inside handler
	protected.Put("/:id", handler.UpdateUser) // self-only & role-escalation check inside handler
	protected.Delete("/:id", adminOnly, handler.DeleteUser)
}

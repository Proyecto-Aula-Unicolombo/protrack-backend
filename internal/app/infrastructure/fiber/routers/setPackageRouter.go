package routers

import (
	"database/sql"
	usepackages "protrack-backend/internal/app/application/UsePackages"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/fiber/handlers/handlerpackages"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetPackageRouter(router fiber.Router, db *sql.DB, storageSvc ...*storage.StorageService) {
	addressPackage := adapters.NewAddressPackageRepositoryPostgres(db)
	comercialInformation := adapters.NewComercialInformationRepositoryPostgres(db)
	senderRepo := adapters.NewSenderRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)
	repoPackage := adapters.NewPackageRepositoryPostgres(db)
	infoDeliveryRepo := adapters.NewInformationDeliveryRepositoryPostgres(db)

	consultPackageUseCase := usepackages.NewConsultPackageUseCase(
		repoPackage, addressPackage, comercialInformation,
		senderRepo, receiverRepo, infoDeliveryRepo,
	)
	listPackagesUseCase := usepackages.NewListPackagesUseCase(
		repoPackage, addressPackage, comercialInformation,
		senderRepo, receiverRepo,
	)
	listPkgToCreateOrderUC := usepackages.NewListPackagesToCreateOrderUseCase(
		repoPackage, addressPackage, receiverRepo,
	)

	packageHandler := handlerpackages.NewPackageHandler(
		nil, nil, consultPackageUseCase, listPackagesUseCase, listPkgToCreateOrderUC, db,
	)
	if len(storageSvc) > 0 {
		packageHandler.SetStorageService(storageSvc[0])
	}

	packages := router.Group("/packages")
	packages.Get("/to-create-order", middleware.RequireRoles("admin", "coord"), packageHandler.ListPackagesToCreateOrder)
	packages.Get("/", middleware.RequireRoles("admin", "coord", "sender"), packageHandler.ListPackages)
	packages.Get("/:id", middleware.RequireRoles("admin", "coord", "driver", "sender"), packageHandler.ConsultPackageByID)
	packages.Patch("/:id/payment", middleware.RequireRoles("admin", "coord"), packageHandler.UpdatePackagePayment)
}

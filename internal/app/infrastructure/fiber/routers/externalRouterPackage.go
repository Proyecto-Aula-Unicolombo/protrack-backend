package routers

import (
	"database/sql"
	usepackages "protrack-backend/internal/app/application/UsePackages"
	services "protrack-backend/internal/app/domain/services/package"
	"protrack-backend/internal/app/infrastructure/adapters"
	externalHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/externalHandler"
	"protrack-backend/internal/app/infrastructure/fiber/handlers/handlerpackages"
	"protrack-backend/internal/app/infrastructure/storage"
	api_key "protrack-backend/internal/externalServices/services"
	"protrack-backend/internal/middleware"
	"time"

	"github.com/gofiber/fiber/v3"
)

func SetExternalRouter(external fiber.Router, db *sql.DB, apiKeyService *api_key.APIKeyService, storageSvc ...*storage.StorageService) {
	senderHandler := externalHandler.NewSenderHandler(apiKeyService)
	regLimiter := middleware.RateLimit(10, time.Minute, func(c fiber.Ctx) string { return "sender-reg:" + c.IP() })
	external.Post("/senders/register", regLimiter, senderHandler.RegisterSender)

	api := external.Group("/api/v1")
	api.Use(middleware.APIKeyAuth(apiKeyService))
	api.Use(middleware.RateLimit(120, time.Minute, func(c fiber.Ctx) string {
		return "apikey:" + c.Get("X-API-Key")
	}))

	addressPackage := adapters.NewAddressPackageRepositoryPostgres(db)
	comercialInformation := adapters.NewComercialInformationRepositoryPostgres(db)
	senderRepo := adapters.NewSenderRepositoryPostgres(db)
	receiverRepo := adapters.NewReceiverRepositoryPostgres(db)
	txProviderRepo := adapters.NewSQLTxProvider(db)
	domainSvc := services.NewValidatePackageService()
	repoPackage := adapters.NewPackageRepositoryPostgres(db)
	infoDeliveryRepo := adapters.NewInformationDeliveryRepositoryPostgres(db)

	createPackageUseCase := usepackages.NewCreatePackageUseCase(
		txProviderRepo, repoPackage, addressPackage, comercialInformation,
		senderRepo, receiverRepo, domainSvc,
	)
	consultPackageUseCase := usepackages.NewConsultPackageUseCase(
		repoPackage, addressPackage, comercialInformation,
		senderRepo, receiverRepo, infoDeliveryRepo,
	)
	cancelPackageUseCase := usepackages.NewCancellPackageUseCase(
		repoPackage, comercialInformation, txProviderRepo,
	)
	listPackagesUseCase := usepackages.NewListPackagesUseCase(
		repoPackage, addressPackage, comercialInformation,
		senderRepo, receiverRepo,
	)
	packageHandler := handlerpackages.NewPackageHandler(
		createPackageUseCase, cancelPackageUseCase, consultPackageUseCase, listPackagesUseCase, nil, db,
	)
	if len(storageSvc) > 0 {
		packageHandler.SetStorageService(storageSvc[0])
	}

	api.Post("/packages", middleware.Idempotency(db, "b2b:create_package"), packageHandler.CreatePackage)
	api.Put("/packages/:numPackage", packageHandler.UpdatePackage)
	api.Get("/packages/number/:numPackage", packageHandler.ConsultPackageByNumPackage)
	api.Delete("/packages/:numPackage", packageHandler.DeletePackage)
	api.Get("/packages", packageHandler.ListPackages)
}

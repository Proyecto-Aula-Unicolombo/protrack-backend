package routers

import (
	"database/sql"
	"protrack-backend/internal/app/application/delivery"
	"protrack-backend/internal/app/domain/services"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	deliveryHandler "protrack-backend/internal/app/infrastructure/fiber/handlers/delivery"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

func SetDeliveryRouter(
	apiv1 fiber.Router,
	db *sql.DB,
	generateReportSvc *services.GenerateReportService,
	storageSvc *storage.StorageService,
	hub *ws.Hub,
) {
	infoDeliveryRepo := adapters.NewInformationDeliveryRepositoryPostgres(db)
	packageRepo := adapters.NewPackageRepositoryPostgres(db)
	txProvider := adapters.NewSQLTxProvider(db)

	reportDeliveryUC := delivery.NewReportDeliveryUseCase(infoDeliveryRepo, packageRepo, txProvider, generateReportSvc)
	reportIncidentUC := delivery.NewReportIncidentUseCase(infoDeliveryRepo, packageRepo, txProvider, generateReportSvc)
	getPackageReportUC := delivery.NewGetPackageReportUseCase(infoDeliveryRepo, packageRepo)

	handler := deliveryHandler.NewDeliveryHandler(
		reportDeliveryUC,
		reportIncidentUC,
		getPackageReportUC,
		db,
		storageSvc,
		generateReportSvc,
		hub,
	)

	opsRoles := middleware.RequireRoles("admin", "coord", "driver")
	viewRoles := middleware.RequireRoles("admin", "coord", "driver", "sender")

	deliveryGroup := apiv1.Group("/delivery")
	deliveryGroup.Post("/report", opsRoles, middleware.Idempotency(db, "delivery:report"), handler.ReportDelivery)
	deliveryGroup.Post("/incident", opsRoles, middleware.Idempotency(db, "delivery:incident"), handler.ReportIncident)
	deliveryGroup.Get("/package/:packageId/report", viewRoles, handler.GetPackageReportByPackageID)
	deliveryGroup.Get("/report/:reportId", viewRoles, handler.GetPackageReportByReportID)
}

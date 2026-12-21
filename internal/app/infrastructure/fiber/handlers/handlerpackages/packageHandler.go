package handlerpackages

import (
	"database/sql"
	"fmt"
	usepackages "protrack-backend/internal/app/application/UsePackages"
	related "protrack-backend/internal/app/application/UsePackages/related"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type CreatePackageRequest struct {
	NumPackage           string                             `json:"numpackage"`
	DescriptionContent   *string                            `json:"descriptioncontent"`
	Weight               *float64                           `json:"weight"`
	Dimension            *string                            `json:"dimension"`
	DeclaredValue        *float64                           `json:"declaredvalue"`
	TypePackage          *string                            `json:"typepackage"`
	IsFragile            bool                               `json:"is_fragile"`
	AddressPackage       *related.AdressPackageInput        `json:"addresspackage"`
	StatusDelivery       *related.StatusDeliveryInput       `json:"statusdelivery"`
	ComercialInformation *related.ComercialInformationInput `json:"comercialinformation"`
	Sender               *related.SenderInput               `json:"sender"`
	Receiver             *related.ReceiverInput             `json:"receiver"`
}

type UpdatePackageRequest struct {
	DescriptionContent   *string  `json:"descriptioncontent"`
	Weight               *float64 `json:"weight"`
	Dimension            *string  `json:"dimension"`
	DeclaredValue        *float64 `json:"declaredvalue"`
	TypePackage          *string  `json:"typepackage"`
	IsFragile            *bool    `json:"is_fragile"`
	DeliveryInstructions *string  `json:"delivery_instructions"`
	Destination          *string  `json:"destination"`
	CostSending          *float64 `json:"cost_sending"`
	IsPaid               *bool    `json:"is_paid"`
}

type PackageHandler struct {
	createUC               *usepackages.CreatePackageUseCase
	cancelleUC             *usepackages.CancelPackageUseCase
	consultUC              *usepackages.ConsultPackageUseCase
	listPkgUC              *usepackages.ListPackagesUseCase
	listPkgToCreateOrderUC *usepackages.ListPackagesToCreateOrderUseCase
	db                     *sql.DB
	storageSvc             *storage.StorageService
}

func NewPackageHandler(
	createUC *usepackages.CreatePackageUseCase,
	cancelleUC *usepackages.CancelPackageUseCase,
	consultUC *usepackages.ConsultPackageUseCase,
	listPkgUC *usepackages.ListPackagesUseCase,
	listPkgToCreateOrderUC *usepackages.ListPackagesToCreateOrderUseCase,
	db ...*sql.DB,
) *PackageHandler {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &PackageHandler{
		createUC:               createUC,
		cancelleUC:             cancelleUC,
		consultUC:              consultUC,
		listPkgUC:              listPkgUC,
		listPkgToCreateOrderUC: listPkgToCreateOrderUC,
		db:                     conn,
	}
}

func (h *PackageHandler) SetStorageService(svc *storage.StorageService) {
	h.storageSvc = svc
}

func (h *PackageHandler) signPackageMedia(resp *usepackages.ResponsePackage) {
	if resp == nil || resp.DeliveryInformation == nil || h.storageSvc == nil {
		return
	}
	resp.DeliveryInformation.PhotoDelivery = h.storageSvc.SignURL(resp.DeliveryInformation.PhotoDelivery)
	resp.DeliveryInformation.SignatureReceived = h.storageSvc.SignURLPtr(resp.DeliveryInformation.SignatureReceived)
}

func (h *PackageHandler) CreatePackage(ctx fiber.Ctx) error {
	var reqArray []CreatePackageRequest
	if err := ctx.Bind().Body(&reqArray); err == nil && len(reqArray) > 0 {
		return h.createMultiplePackages(ctx, reqArray)
	}

	var req CreatePackageRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"message": "invalid request format",
		})
	}

	return h.createSinglePackage(ctx, req)
}

func (h *PackageHandler) createSinglePackage(ctx fiber.Ctx, req CreatePackageRequest) error {
	senderDoc, _ := ctx.Locals("sender_document").(string)
	senderID := middleware.GetSenderID(ctx)
	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant", "message": "Contexto de empresa inválido"})
	}
	if h.db != nil {
		quotaSvc := saas.NewQuotaService(h.db)
		if err := quotaSvc.CheckPackageQuota(ctx.Context(), tenantID, 1); err != nil {
			return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "quota_exceeded", "message": err.Error()})
		}
	}

	input := usepackages.CreatePackageInput{
		TenantID:             tenantID,
		NumPackage:           req.NumPackage,
		DescriptionContent:   req.DescriptionContent,
		Weight:               req.Weight,
		Dimension:            req.Dimension,
		DeclaredValue:        req.DeclaredValue,
		TypePackage:          req.TypePackage,
		IsFragile:            req.IsFragile,
		AddressPackage:       req.AddressPackage,
		StatusDelivery:       req.StatusDelivery,
		ComercialInformation: req.ComercialInformation,
		Receiver:             req.Receiver,
		SenderID:             senderID,
		SenderDocument:       senderDoc,
	}

	output, err := h.createUC.Execute(middleware.RequestContext(ctx), input)
	if err != nil {
		return h.handleErrorCreate(ctx, err)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":    "package created successfully",
		"id":         output.ID,
		"numpackage": output.NumPackage,
	})
}

func (h *PackageHandler) createMultiplePackages(ctx fiber.Ctx, requests []CreatePackageRequest) error {
	senderDoc, _ := ctx.Locals("sender_document").(string)
	senderID := middleware.GetSenderID(ctx)
	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant", "message": "Contexto de empresa inválido"})
	}
	if h.db != nil {
		quotaSvc := saas.NewQuotaService(h.db)
		if err := quotaSvc.CheckPackageQuota(ctx.Context(), tenantID, len(requests)); err != nil {
			return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "quota_exceeded", "message": err.Error()})
		}
	}

	inputs := make([]usepackages.CreatePackageInput, len(requests))
	for i, req := range requests {
		inputs[i] = usepackages.CreatePackageInput{
			TenantID:             tenantID,
			NumPackage:           req.NumPackage,
			DescriptionContent:   req.DescriptionContent,
			Weight:               req.Weight,
			Dimension:            req.Dimension,
			DeclaredValue:        req.DeclaredValue,
			TypePackage:          req.TypePackage,
			IsFragile:            req.IsFragile,
			AddressPackage:       req.AddressPackage,
			StatusDelivery:       req.StatusDelivery,
			ComercialInformation: req.ComercialInformation,
			SenderID:             senderID,
			SenderDocument:       senderDoc,
			Receiver:             req.Receiver,
		}
	}

	outputs, err := h.createUC.ExecuteBulk(middleware.RequestContext(ctx), inputs)
	if err != nil {
		return h.handleErrorCreate(ctx, err)
	}

	packagesCreated := make([]fiber.Map, len(outputs))
	for i, output := range outputs {
		packagesCreated[i] = fiber.Map{
			"id":         output.ID,
			"numpackage": output.NumPackage,
		}
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":  fmt.Sprintf("%d packages created successfully", len(outputs)),
		"packages": packagesCreated,
	})
}

// UpdatePackage implements CU08 + RN-15 (B2B sender or admin updates a non-delivered package).
func (h *PackageHandler) UpdatePackage(ctx fiber.Ctx) error {
	if h.db == nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_unavailable"})
	}
	numPackage := ctx.Params("numPackage")
	if numPackage == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_numpackage", "message": "numPackage es requerido"})
	}

	var req UpdatePackageRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request", "message": "Cuerpo inválido"})
	}

	tid, isGlobal := middleware.FilterTenantID(ctx)
	var pkgID, senderID, addrID, comID uint
	var status string
	var currentWeight sql.NullFloat64
	var currentFragile bool
	err := h.db.QueryRow(`
		SELECT id, idsender, idaddresspackage, idcomercialinformation, status, weight, is_fragile
		FROM packages
		WHERE numpackage = $1 AND ($2::boolean = true OR tenant_id = $3)
	`, numPackage, isGlobal, tid).Scan(&pkgID, &senderID, &addrID, &comID, &status, &currentWeight, &currentFragile)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
	}

	authSenderID := middleware.GetSenderID(ctx)
	if authSenderID > 0 && authSenderID != senderID {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "No tienes permisos sobre este paquete"})
	}

	// RN-15: No actualizar paquetes entregados, cancelados o ya en camino
	if status == "entregado" || status == "cancelado" || status == "en camino" {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"error":   "package_immutable",
			"message": "No se puede modificar un paquete en estado " + status,
		})
	}

	// Validate RN-08, RN-09, RN-10, RN-11
	nextWeight := currentWeight.Float64
	if req.Weight != nil {
		if *req.Weight <= 0 {
			return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{"error": "business_rule_violation", "message": "El peso debe ser mayor que 0"})
		}
		nextWeight = *req.Weight
	}
	nextFragile := currentFragile
	if req.IsFragile != nil {
		nextFragile = *req.IsFragile
	}
	if nextFragile && nextWeight > 30.0 {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{"error": "business_rule_violation", "message": "Paquetes frágiles no pueden superar 30.0 kg (RN-10)"})
	}
	if req.DeclaredValue != nil && *req.DeclaredValue < 0 {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{"error": "business_rule_violation", "message": "El valor declarado no puede ser negativo (RN-11)"})
	}
	if req.CostSending != nil && *req.CostSending <= 0 {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{"error": "business_rule_violation", "message": "El costo de envío debe ser mayor a 0 (RN-08)"})
	}

	tx, err := h.db.Begin()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		UPDATE packages
		SET descriptioncontent = COALESCE($1, descriptioncontent),
		    weight = COALESCE($2, weight),
		    dimension = COALESCE($3, dimension),
		    declared_value = COALESCE($4, declared_value),
		    type_package = COALESCE($5, type_package),
		    is_fragile = COALESCE($6, is_fragile),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $7
	`, req.DescriptionContent, req.Weight, req.Dimension, req.DeclaredValue, req.TypePackage, req.IsFragile, pkgID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_failed"})
	}

	if req.Destination != nil || req.DeliveryInstructions != nil {
		_, err = tx.Exec(`
			UPDATE addresspackages
			SET destination = COALESCE($1, destination),
			    delivery_instructions = COALESCE($2, delivery_instructions)
			WHERE id = $3
		`, req.Destination, req.DeliveryInstructions, addrID)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_address_failed"})
		}
	}

	if req.CostSending != nil || req.IsPaid != nil {
		_, err = tx.Exec(`
			UPDATE comercialinformations
			SET cost_sending = COALESCE($1, cost_sending),
			    is_paid = COALESCE($2, is_paid)
			WHERE id = $3
		`, req.CostSending, req.IsPaid, comID)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_commercial_failed"})
		}
	}

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message":    "Paquete actualizado correctamente",
		"id":         pkgID,
		"numpackage": numPackage,
	})
}

// UpdatePackagePayment marks a package freight fee as paid/unpaid (Admin/Coord financial reconciliation).
func (h *PackageHandler) UpdatePackagePayment(ctx fiber.Ctx) error {
	if h.db == nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_unavailable"})
	}
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id", "message": "ID inválido"})
	}
	var req struct {
		IsPaid           bool   `json:"is_paid"`
		PaymentReference string `json:"payment_reference,omitempty"`
		PaymentGateway   string `json:"payment_gateway,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	tid, isGlobal := middleware.FilterTenantID(ctx)
	res, err := h.db.Exec(`
		UPDATE comercialinformations c
		SET is_paid = $1,
		    payment_reference = COALESCE(NULLIF($2, ''), c.payment_reference),
		    payment_gateway = COALESCE(NULLIF($3, ''), c.payment_gateway),
		    paid_at = CASE WHEN $1 THEN CURRENT_TIMESTAMP ELSE NULL END
		FROM packages p
		WHERE p.idcomercialinformation = c.id AND p.id = $4
		  AND ($5::boolean = true OR p.tenant_id = $6)
	`, req.IsPaid, req.PaymentReference, req.PaymentGateway, id, isGlobal, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_failed"})
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found"})
	}

	return ctx.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "Estado de recaudo actualizado",
		"is_paid": req.IsPaid,
	})
}

func (h *PackageHandler) DeletePackage(ctx fiber.Ctx) error {
	numPackage := ctx.Params("numPackage")
	if numPackage == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"message": "invalid request: numPackage is required",
		})
	}

	senderID := middleware.GetSenderID(ctx)
	if err := h.cancelleUC.ExecuteForSender(middleware.RequestContext(ctx), numPackage, senderID); err != nil {
		return h.handleErrorCancel(ctx, err)
	}

	return ctx.Status(fiber.StatusNoContent).Send(nil)
}

func (h *PackageHandler) ConsultPackageByNumPackage(ctx fiber.Ctx) error {
	numPackage := ctx.Params("numPackage")
	if numPackage == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_numpackage",
			"message": "NumPackage is required",
		})
	}

	senderID := middleware.GetSenderID(ctx)
	if senderID == 0 {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error":   "unauthorized",
			"message": "Invalid sender authentication",
		})
	}

	response, err := h.consultUC.Execute(usepackages.CheckAccessInput{
		Ctx:        middleware.RequestContext(ctx),
		NumPackage: &numPackage,
		AuthType:   "api_key",
		SenderID:   &senderID,
	})
	if err != nil {
		return h.handleErrorConsultOrList(ctx, err)
	}
	h.signPackageMedia(response)

	return ctx.JSON(response)
}

func (h *PackageHandler) ConsultPackageByID(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_id",
			"message": "ID must be a valid number",
		})
	}

	packageID := uint(id)
	userRole := middleware.GetUserRole(ctx)
	senderID := middleware.GetSenderID(ctx)

	input := usepackages.CheckAccessInput{
		Ctx:       middleware.RequestContext(ctx),
		PackageID: &packageID,
		AuthType:  "jwt",
		UserRole:  userRole,
	}
	if userRole == "sender" && senderID > 0 {
		input.AuthType = "api_key"
		input.SenderID = &senderID
	}

	response, err := h.consultUC.Execute(input)
	if err != nil {
		return h.handleErrorConsultOrList(ctx, err)
	}
	h.signPackageMedia(response)

	return ctx.JSON(response)
}

func (h *PackageHandler) ListPackages(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)

	authType := getAuthType(ctx)
	userRole := middleware.GetUserRole(ctx)
	senderID := middleware.GetSenderID(ctx)

	// If logged in as B2B portal sender via JWT, restrict to their own packages
	if userRole == "sender" && senderID > 0 {
		authType = "api_key"
	}

	input := usepackages.ListPackagesInput{
		Ctx:      middleware.RequestContext(ctx),
		Limit:    params.Limit,
		Offset:   params.Offset,
		AuthType: authType,
		UserRole: userRole,
	}
	if senderID != 0 {
		input.SenderID = &senderID
	}

	packages, total, err := h.listPkgUC.Execute(input)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error":   "internal_error",
			"message": "Could not get packages",
		})
	}
	if packages == nil {
		packages = []*usepackages.ResponsePackage{}
	}

	// Query true total count strictly scoped by tenant (or global for superadmin)
	if h.db != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		var realTotal int64
		if authType == "api_key" && senderID > 0 {
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM packages WHERE idsender = $1 AND ($2::boolean = true OR tenant_id = $3)`, senderID, isGlobal, tid).Scan(&realTotal); err == nil {
				total = realTotal
			}
		} else {
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM packages WHERE ($1::boolean = true OR tenant_id = $2)`, isGlobal, tid).Scan(&realTotal); err == nil {
				total = realTotal
			}
		}
	}

	return ctx.JSON(utils.NewPaginationResponse(packages, int(total), params.Page, params.Limit))
}

func (h *PackageHandler) ListPackagesToCreateOrder(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)

	packages, total, err := h.listPkgToCreateOrderUC.Execute(usepackages.ListPackagesToCreateOrderInput{
		Ctx:    middleware.RequestContext(ctx),
		Limit:  params.Limit,
		Offset: params.Offset,
	})
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error":   "internal_error",
			"message": "Could not get packages",
		})
	}
	if packages == nil {
		packages = []*usepackages.ListPackagesToCreateOrderOutput{}
	}

	return ctx.JSON(utils.NewPaginationResponse(packages, int(total), params.Page, params.Limit))
}

func getAuthType(c fiber.Ctx) string {
	if c.Locals("user_role") != nil {
		return "jwt"
	}
	if c.Locals("sender_id") != nil {
		return "api_key"
	}
	return ""
}

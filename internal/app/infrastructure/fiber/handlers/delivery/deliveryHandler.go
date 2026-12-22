package delivery

import (
	"database/sql"
	"errors"
	"io"
	"log"
	"path/filepath"
	"protrack-backend/internal/app/application/delivery"
	"protrack-backend/internal/app/domain/services"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/middleware"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type ReportDeliveryRequest struct {
	PackageID         uint     `json:"package_id"`
	Observation       *string  `json:"observation"`
	SignatureReceived *string  `json:"signature_received"`
	PhotoDelivery     string   `json:"photo_delivery"`
	Latitude          *float64 `json:"latitude,omitempty"`
	Longitude         *float64 `json:"longitude,omitempty"`
	RecordedAt        *string  `json:"recorded_at,omitempty"`
}

type ReportIncidentRequest struct {
	PackageID           uint     `json:"package_id"`
	OrderID             *uint    `json:"order_id,omitempty"`
	Category            string   `json:"category,omitempty"`
	Severity            string   `json:"severity,omitempty"`
	ReasonCancellation  *string  `json:"reason_cancellation"`
	Observation         *string  `json:"observation"`
	PhotoEvidence       *string  `json:"photo_evidence"`
	Status              string   `json:"status"`
	Latitude            *float64 `json:"latitude,omitempty"`
	Longitude           *float64 `json:"longitude,omitempty"`
	MarkPackageIncident *bool    `json:"mark_package_incident,omitempty"`
}

type DeliveryHandler struct {
	reportDeliveryUC   *delivery.ReportDeliveryUseCase
	reportIncidentUC   *delivery.ReportIncidentUseCase
	getPackageReportUC *delivery.GetPackageReportUseCase
	db                 *sql.DB
	storageSvc         *storage.StorageService
	generateReportSvc  *services.GenerateReportService
	hub                *ws.Hub
}

func NewDeliveryHandler(
	reportDeliveryUC *delivery.ReportDeliveryUseCase,
	reportIncidentUC *delivery.ReportIncidentUseCase,
	getPackageReportUC *delivery.GetPackageReportUseCase,
	db *sql.DB,
	storageSvc *storage.StorageService,
	generateReportSvc *services.GenerateReportService,
	hub *ws.Hub,
) *DeliveryHandler {
	return &DeliveryHandler{
		reportDeliveryUC:   reportDeliveryUC,
		reportIncidentUC:   reportIncidentUC,
		getPackageReportUC: getPackageReportUC,
		db:                 db,
		storageSvc:         storageSvc,
		generateReportSvc:  generateReportSvc,
		hub:                hub,
	}
}

// ReportDelivery implements CU21, RN-30 (mandatory photo), RN-31 (immutability/no double delivery),
// Ley 527 SHA-256 evidence sealing, automatic Entrega stop + order completion when all packages are delivered.
func (h *DeliveryHandler) ReportDelivery(ctx fiber.Ctx) error {
	var req ReportDeliveryRequest

	callerTenantID := middleware.GetTenantID(ctx)
	quotaSvc := saas.NewQuotaService(h.db)
	if strings.HasPrefix(ctx.Get("Content-Type"), "multipart/form-data") {
		pkgID, err := strconv.ParseUint(ctx.FormValue("package_id"), 10, 32)
		if err != nil || pkgID == 0 {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "package_id es requerido"})
		}
		req.PackageID = uint(pkgID)
		if obs := ctx.FormValue("observation"); obs != "" {
			req.Observation = &obs
		}
		if latStr := ctx.FormValue("latitude"); latStr != "" {
			if v, err := strconv.ParseFloat(latStr, 64); err == nil {
				req.Latitude = &v
			}
		}
		if lngStr := ctx.FormValue("longitude"); lngStr != "" {
			if v, err := strconv.ParseFloat(lngStr, 64); err == nil {
				req.Longitude = &v
			}
		}
		if photoFile, err := ctx.FormFile("photo_delivery"); err == nil && photoFile != nil {
			f, err := photoFile.Open()
			if err == nil {
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if h.storageSvc != nil && len(data) > 0 {
					if err := quotaSvc.CheckStorageQuota(ctx.Context(), callerTenantID, int64(len(data))); err != nil {
						return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
					}
					obj, err := h.storageSvc.SaveBytesForTenant(callerTenantID, data, "pod", filepath.Ext(photoFile.Filename), photoFile.Header.Get("Content-Type"))
					if err == nil {
						quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
						req.PhotoDelivery = obj.URL
					}
				}
			}
		} else {
			req.PhotoDelivery = ctx.FormValue("photo_delivery")
		}
		if sigFile, err := ctx.FormFile("signature_received"); err == nil && sigFile != nil {
			f, err := sigFile.Open()
			if err == nil {
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if h.storageSvc != nil && len(data) > 0 {
					if err := quotaSvc.CheckStorageQuota(ctx.Context(), callerTenantID, int64(len(data))); err != nil {
						return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
					}
					obj, err := h.storageSvc.SaveBytesForTenant(callerTenantID, data, "signatures", filepath.Ext(sigFile.Filename), sigFile.Header.Get("Content-Type"))
					if err == nil {
						quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
						req.SignatureReceived = &obj.URL
					}
				}
			}
		} else if sigStr := ctx.FormValue("signature_received"); sigStr != "" {
			req.SignatureReceived = &sigStr
		}
	} else {
		if err := ctx.Bind().Body(&req); err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request", "message": "Cuerpo de petición inválido"})
		}
	}

	// RN-30: Mandatory valid delivery photo
	if req.PackageID == 0 || strings.TrimSpace(req.PhotoDelivery) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "package_id y photo_delivery son obligatorios para confirmar la entrega (RN-30)",
		})
	}

	// Persist photo & optional signature in Object Storage (MinIO/disk) and compute SHA-256 hash (Ley 527)
	photoURL := req.PhotoDelivery
	var evidenceHash string
	if h.storageSvc != nil {
		if est := saas.EstimateBase64Bytes(req.PhotoDelivery); est > 0 {
			if err := quotaSvc.CheckStorageQuota(ctx.Context(), callerTenantID, est); err != nil {
				return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
			}
		}
		obj, err := h.storageSvc.SaveMediaForTenant(callerTenantID, req.PhotoDelivery, "pod")
		if err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":   "invalid_photo",
				"message": "No se pudo procesar la fotografía de entrega: " + err.Error(),
			})
		}
		quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
		photoURL = obj.URL
		evidenceHash = obj.SHA256Hash
	}

	var sigURL *string
	if req.SignatureReceived != nil && strings.TrimSpace(*req.SignatureReceived) != "" {
		if h.storageSvc != nil {
			if est := saas.EstimateBase64Bytes(*req.SignatureReceived); est > 0 {
				if err := quotaSvc.CheckStorageQuota(ctx.Context(), callerTenantID, est); err != nil {
					return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
				}
			}
			if obj, err := h.storageSvc.SaveMediaForTenant(callerTenantID, *req.SignatureReceived, "signatures"); err == nil {
				quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
				sigURL = &obj.URL
			}
		} else {
			sigURL = req.SignatureReceived
		}
	}

	deliveredAt := time.Now().UTC()
	if req.RecordedAt != nil && *req.RecordedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, *req.RecordedAt); err == nil {
			deliveredAt = parsed
		}
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error", "message": "Error iniciando transacción"})
	}
	defer tx.Rollback()

	var pkgStatus string
	var orderID sql.NullInt64
	var orderDriverID sql.NullInt64
	var tenantID uint
	err = tx.QueryRowContext(ctx.Context(), `
		SELECT p.status, p.idorder, p.tenant_id, o.iddriver
		FROM packages p
		LEFT JOIN orders o ON o.id = p.idorder
		WHERE p.id = $1
		FOR UPDATE OF p
	`, req.PackageID).Scan(&pkgStatus, &orderID, &tenantID, &orderDriverID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
		}
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	if !middleware.GetScope(ctx).CanAccessTenant(tenantID) {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
	}

	// RN-05: Driver can only deliver packages in their own assigned order
	if middleware.GetUserRole(ctx) == "driver" {
		did := middleware.GetDriverID(ctx)
		if did == nil || !orderDriverID.Valid || uint(orderDriverID.Int64) != *did {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "forbidden",
				"message": "No tienes permisos para reportar la entrega de este paquete",
			})
		}
	}

	// RN-31: Immutability — prevent double delivery
	if pkgStatus == states.PackageDelivered {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error":   "package_already_delivered",
			"message": "Este paquete ya fue entregado y su evidencia es inmutable (RN-31)",
		})
	}
	if pkgStatus == states.PackageCancelled {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error":   "package_cancelled",
			"message": "No se puede entregar un paquete cancelado",
		})
	}

	var deliveryID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO informationdeliveries (tenant_id, observations, signature_received, photo_delivery, evidence_hash, delivered_lat, delivered_lng, delivered_at, idpackage)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (idpackage) DO UPDATE SET
			observations = EXCLUDED.observations,
			signature_received = EXCLUDED.signature_received,
			photo_delivery = EXCLUDED.photo_delivery,
			evidence_hash = EXCLUDED.evidence_hash,
			delivered_lat = EXCLUDED.delivered_lat,
			delivered_lng = EXCLUDED.delivered_lng,
			delivered_at = EXCLUDED.delivered_at
		RETURNING id
	`, tenantID, req.Observation, sigURL, photoURL, evidenceHash, req.Latitude, req.Longitude, deliveredAt, req.PackageID).Scan(&deliveryID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "pod_save_failed", "message": "Error guardando comprobante POD"})
	}

	_, err = tx.ExecContext(ctx.Context(), `
		UPDATE packages
		SET status = 'entregado', delivered_at = $1, updated_at = CURRENT_TIMESTAMP
		WHERE id = $2
	`, deliveredAt, req.PackageID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "package_update_failed"})
	}

	// CU21: Register Entrega stop + GPS track when coordinates are provided
	orderCompleted := false
	if orderID.Valid && orderID.Int64 > 0 {
		oid := uint(orderID.Int64)
		if req.Latitude != nil && req.Longitude != nil && (*req.Latitude != 0 || *req.Longitude != 0) {
			_, _ = tx.ExecContext(ctx.Context(), `
				INSERT INTO deliverystops (tenant_id, stoplocation, typestop, timestamp, description, evidence, priority, idorder, idpackage)
				VALUES ($1, ST_SetSRID(ST_MakePoint($2, $3), 4326)::geography, 'Entrega', $4, $5, $6, 5, $7, $8)
			`, tenantID, *req.Longitude, *req.Latitude, deliveredAt, req.Observation, photoURL, oid, req.PackageID)
			_, _ = tx.ExecContext(ctx.Context(), `
				INSERT INTO tracks (tenant_id, timestamp, recorded_at, location, idorder)
				VALUES ($1, CURRENT_TIMESTAMP, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326)::geography, $5)
			`, tenantID, deliveredAt, *req.Longitude, *req.Latitude, oid)
		}

		// Auto-complete order cleanly when ALL packages in the order are delivered (keeping idvehicle intact!)
		var remaining int
		if err := tx.QueryRowContext(ctx.Context(), `
			SELECT COUNT(*) FROM packages WHERE idorder = $1 AND status NOT IN ('entregado', 'cancelado')
		`, oid).Scan(&remaining); err == nil && remaining == 0 {
			_, _ = tx.ExecContext(ctx.Context(), `
				UPDATE orders SET status = 'entregado', completed_at = CURRENT_TIMESTAMP WHERE id = $1
			`, oid)
			orderCompleted = true
		}
	}

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	// Async report via RabbitMQ / SMTP (CU11, RN-33, RN-34)
	if h.generateReportSvc != nil {
		go func(pid uint) {
			if err := h.generateReportSvc.Execute(pid); err != nil {
				log.Printf("[REPORT] error generando reporte entrega pkg#%d: %v", pid, err)
			}
		}(req.PackageID)
	}

	if h.hub != nil && orderID.Valid {
		h.hub.BroadcastToOrderInTenant(ws.WebSocketMessage{
			Type: "delivery_update",
			Payload: fiber.Map{
				"package_id":      req.PackageID,
				"order_id":        uint(orderID.Int64),
				"status":          "entregado",
				"order_completed": orderCompleted,
				"delivered_at":    deliveredAt.Format(time.RFC3339),
			},
		}, uint(orderID.Int64), tenantID)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Entrega confirmada correctamente",
		"data": fiber.Map{
			"delivery_id":     deliveryID,
			"order_id":        uint(orderID.Int64),
			"package_id":      req.PackageID,
			"status":          "entregado",
			"photo_delivery":  h.storageSvc.SignURL(photoURL),
			"evidence_hash":   evidenceHash,
			"order_completed": orderCompleted,
			"delivered_at":    deliveredAt.Format(time.RFC3339),
		},
	})
}

// ReportIncident implements CU19, RN-29, RN-31 (no POD overwrite), RN-32 (unified incidents table + stop + report).
func (h *DeliveryHandler) ReportIncident(ctx fiber.Ctx) error {
	var req ReportIncidentRequest
	callerTenantID := middleware.GetTenantID(ctx)
	quotaSvc := saas.NewQuotaService(h.db)
	if strings.HasPrefix(ctx.Get("Content-Type"), "multipart/form-data") {
		if pkgID, err := strconv.ParseUint(ctx.FormValue("package_id"), 10, 32); err == nil {
			req.PackageID = uint(pkgID)
		}
		if ordID, err := strconv.ParseUint(ctx.FormValue("order_id"), 10, 32); err == nil && ordID > 0 {
			v := uint(ordID)
			req.OrderID = &v
		}
		req.Category = ctx.FormValue("category")
		req.Severity = ctx.FormValue("severity")
		if r := ctx.FormValue("reason_cancellation"); r != "" {
			req.ReasonCancellation = &r
		}
		if obs := ctx.FormValue("observation"); obs != "" {
			req.Observation = &obs
		}
		if latStr := ctx.FormValue("latitude"); latStr != "" {
			if v, err := strconv.ParseFloat(latStr, 64); err == nil {
				req.Latitude = &v
			}
		}
		if lngStr := ctx.FormValue("longitude"); lngStr != "" {
			if v, err := strconv.ParseFloat(lngStr, 64); err == nil {
				req.Longitude = &v
			}
		}
		if photoFile, err := ctx.FormFile("photo_evidence"); err == nil && photoFile != nil {
			f, err := photoFile.Open()
			if err == nil {
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if h.storageSvc != nil && len(data) > 0 {
					obj, err := h.storageSvc.SaveBytesForTenant(callerTenantID, data, "incidents", filepath.Ext(photoFile.Filename), photoFile.Header.Get("Content-Type"))
					if err == nil {
						quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
						req.PhotoEvidence = &obj.URL
					}
				}
			}
		}
	} else {
		if err := ctx.Bind().Body(&req); err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request", "message": "Cuerpo inválido"})
		}
	}

	if req.PackageID == 0 && (req.OrderID == nil || *req.OrderID == 0) {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "Se requiere package_id o order_id para reportar un incidente",
		})
	}

	description := ""
	if req.Observation != nil && strings.TrimSpace(*req.Observation) != "" {
		description = strings.TrimSpace(*req.Observation)
	} else if req.ReasonCancellation != nil && strings.TrimSpace(*req.ReasonCancellation) != "" {
		description = strings.TrimSpace(*req.ReasonCancellation)
	}
	if description == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "La descripción u observación del incidente es obligatoria (RN-32)",
		})
	}

	category := normalizeIncidentCategory(req.Category, req.ReasonCancellation)
	severity := normalizeSeverity(req.Severity, category)

	var evidenceURL *string
	var evidenceHash *string
	if req.PhotoEvidence != nil && strings.TrimSpace(*req.PhotoEvidence) != "" {
		if h.storageSvc != nil {
			if est := saas.EstimateBase64Bytes(*req.PhotoEvidence); est > 0 {
				if err := quotaSvc.CheckStorageQuota(ctx.Context(), callerTenantID, est); err != nil {
					return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
				}
			}
			obj, err := h.storageSvc.SaveMediaForTenant(callerTenantID, *req.PhotoEvidence, "incidents")
			if err != nil {
				return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_evidence", "message": err.Error()})
			}
			quotaSvc.RecordStorageUsage(ctx.Context(), callerTenantID, int64(obj.SizeBytes))
			evidenceURL = &obj.URL
			evidenceHash = &obj.SHA256Hash
		} else {
			evidenceURL = req.PhotoEvidence
		}
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var resolvedOrderID uint
	var driverID *uint
	var tenantID uint
	var pkgStatus string

	if req.PackageID > 0 {
		var oid, did sql.NullInt64
		err := tx.QueryRowContext(ctx.Context(), `
			SELECT p.status, p.idorder, p.tenant_id, o.iddriver
			FROM packages p
			LEFT JOIN orders o ON o.id = p.idorder
			WHERE p.id = $1
			FOR UPDATE OF p
		`, req.PackageID).Scan(&pkgStatus, &oid, &tenantID, &did)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
			}
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(tenantID) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
		}

		// RN-31: NEVER overwrite POD of an already delivered package!
		if pkgStatus == states.PackageDelivered {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "package_already_delivered",
				"message": "No se puede reportar un incidente sobre un paquete ya entregado (RN-31)",
			})
		}

		if oid.Valid {
			resolvedOrderID = uint(oid.Int64)
		}
		if did.Valid {
			v := uint(did.Int64)
			driverID = &v
		}
	} else if req.OrderID != nil {
		resolvedOrderID = *req.OrderID
		var did sql.NullInt64
		err := tx.QueryRowContext(ctx.Context(), `SELECT tenant_id, iddriver FROM orders WHERE id = $1`, resolvedOrderID).Scan(&tenantID, &did)
		if err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(tenantID) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
		}
		if did.Valid {
			v := uint(did.Int64)
			driverID = &v
		}
	}

	if middleware.GetUserRole(ctx) == "driver" {
		callerDid := middleware.GetDriverID(ctx)
		if callerDid == nil || (driverID != nil && *driverID != *callerDid) {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "forbidden",
				"message": "Solo puedes reportar incidentes en tus propias órdenes",
			})
		}
		driverID = callerDid
	}

	if resolvedOrderID == 0 {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"error":   "package_unassigned",
			"message": "El paquete aún no pertenece a una orden activa",
		})
	}

	// Determine lat/lng (fallback to latest order track, then tenant default coords)
	lat, lng := 10.3910, -75.4794
	_ = tx.QueryRowContext(ctx.Context(), `SELECT COALESCE(default_lat, 10.3910), COALESCE(default_lng, -75.4794) FROM tenants WHERE id = $1`, tenantID).Scan(&lat, &lng)
	if req.Latitude != nil && req.Longitude != nil && (*req.Latitude != 0 || *req.Longitude != 0) {
		lat, lng = *req.Latitude, *req.Longitude
	} else {
		var lastLat, lastLng float64
		if err := tx.QueryRowContext(ctx.Context(), `
			SELECT ST_Y(location::geometry), ST_X(location::geometry)
			FROM tracks WHERE idorder = $1 ORDER BY recorded_at DESC LIMIT 1
		`, resolvedOrderID).Scan(&lastLat, &lastLng); err == nil {
			lat, lng = lastLat, lastLng
		}
	}

	// 1. Always insert DeliveryStop of type 'Incidente' with priority 10 (RN-29)
	var stopID uint
	var pkgIDArg interface{}
	if req.PackageID > 0 {
		pkgIDArg = req.PackageID
	}
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO deliverystops (tenant_id, stoplocation, typestop, timestamp, description, evidence, priority, idorder, idpackage)
		VALUES ($1, ST_SetSRID(ST_MakePoint($2, $3), 4326)::geography, 'Incidente', CURRENT_TIMESTAMP, $4, $5, 10, $6, $7)
		RETURNING id
	`, tenantID, lng, lat, description, evidenceURL, resolvedOrderID, pkgIDArg).Scan(&stopID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "stop_create_failed"})
	}

	// 2. Insert unified Incident record (Horizon 1 native persistence)
	var incidentID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO incidents (tenant_id, idorder, idpackage, iddriver, idstop, category, severity, status, description, evidence_url, evidence_hash, latitude, longitude)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'abierto', $8, $9, $10, $11, $12)
		RETURNING id
	`, tenantID, resolvedOrderID, pkgIDArg, driverID, stopID, category, severity, description, evidenceURL, evidenceHash, lat, lng).Scan(&incidentID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "incident_create_failed"})
	}

	// 3. Update package status & informationdeliveries for package-impacting incidents (never closing whole order on minor traffic!)
	isPackageImpacting := category == "damaged_package" || category == "recipient_not_home" || category == "wrong_address" ||
		(req.MarkPackageIncident != nil && *req.MarkPackageIncident) || strings.EqualFold(req.Status, "incidente")
	if req.PackageID > 0 && isPackageImpacting {
		reasonText := category
		if req.ReasonCancellation != nil && strings.TrimSpace(*req.ReasonCancellation) != "" {
			reasonText = strings.TrimSpace(*req.ReasonCancellation)
		}
		_, err = tx.ExecContext(ctx.Context(), `
			INSERT INTO informationdeliveries (tenant_id, observations, photo_delivery, evidence_hash, reason_cancellation, delivered_lat, delivered_lng, idpackage)
			VALUES ($1, $2, COALESCE($3, ''), $4, $5, $6, $7, $8)
			ON CONFLICT (idpackage) DO UPDATE SET
				observations = EXCLUDED.observations,
				photo_delivery = COALESCE(NULLIF(EXCLUDED.photo_delivery, ''), informationdeliveries.photo_delivery),
				evidence_hash = COALESCE(EXCLUDED.evidence_hash, informationdeliveries.evidence_hash),
				reason_cancellation = EXCLUDED.reason_cancellation
		`, tenantID, description, evidenceURL, evidenceHash, reasonText, lat, lng, req.PackageID)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "info_delivery_failed"})
		}

		// Only transition package to 'incidente' if it's a package-level issue (not traffic/road_hazard delay)
		if category != "traffic" && category != "road_hazard" {
			_, _ = tx.ExecContext(ctx.Context(), `
				UPDATE packages SET status = 'incidente', updated_at = CURRENT_TIMESTAMP WHERE id = $1
			`, req.PackageID)
		}
	}

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	// Async incident email report
	if h.generateReportSvc != nil && req.PackageID > 0 {
		go func(pid uint) {
			if err := h.generateReportSvc.Execute(pid); err != nil {
				log.Printf("[REPORT] error generando reporte incidente pkg#%d: %v", pid, err)
			}
		}(req.PackageID)
	}

	// Broadcast live incident alert to Admin/Coord panel
	if h.hub != nil {
		h.hub.BroadcastToOrderInTenant(ws.WebSocketMessage{
			Type: "incident_alert",
			Payload: fiber.Map{
				"incident_id": incidentID,
				"order_id":    resolvedOrderID,
				"package_id":  req.PackageID,
				"category":    category,
				"severity":    severity,
				"status":      "Abierto",
				"description": description,
				"latitude":    lat,
				"longitude":   lng,
				"created_at":  time.Now().UTC().Format(time.RFC3339),
			},
		}, resolvedOrderID, tenantID)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Incidente registrado correctamente",
		"data": fiber.Map{
			"incident_id":  incidentID,
			"stop_id":      stopID,
			"order_id":     resolvedOrderID,
			"package_id":   req.PackageID,
			"category":     category,
			"severity":     severity,
			"status":       "Abierto",
			"evidence_url": h.storageSvc.SignURLPtr(evidenceURL),
			"latitude":     lat,
			"longitude":    lng,
		},
	})
}

func (h *DeliveryHandler) GetPackageReportByPackageID(ctx fiber.Ctx) error {
	packageID, err := strconv.ParseUint(ctx.Params("packageId"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_package_id", "message": "Package ID inválido"})
	}

	if h.db != nil {
		var pkgTenant, pkgSender uint
		var orderDriver sql.NullInt64
		if err := h.db.QueryRowContext(ctx.Context(), `
			SELECT p.tenant_id, p.idsender, o.iddriver
			FROM packages p LEFT JOIN orders o ON o.id = p.idorder
			WHERE p.id = $1
		`, packageID).Scan(&pkgTenant, &pkgSender, &orderDriver); err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Reporte no encontrado"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(pkgTenant) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Reporte no encontrado"})
		}
		if middleware.GetUserRole(ctx) == "sender" && middleware.GetSenderID(ctx) != pkgSender {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes consultar reportes de tus paquetes"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !orderDriver.Valid || uint(orderDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes consultar reportes de tus entregas"})
			}
		}
	}

	report, err := h.getPackageReportUC.ExecuteByPackageID(middleware.RequestContext(ctx), uint(packageID))
	if err != nil {
		return h.handleError(ctx, err)
	}
	report.PhotoDelivery = h.storageSvc.SignURL(report.PhotoDelivery)
	report.SignatureReceived = h.storageSvc.SignURLPtr(report.SignatureReceived)

	return ctx.JSON(fiber.Map{"data": report})
}

func (h *DeliveryHandler) GetPackageReportByReportID(ctx fiber.Ctx) error {
	reportID, err := strconv.ParseUint(ctx.Params("reportId"), 10, 32)
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_report_id", "message": "Report ID inválido"})
	}

	if h.db != nil {
		var pkgTenant, pkgSender uint
		var orderDriver sql.NullInt64
		if err := h.db.QueryRowContext(ctx.Context(), `
			SELECT p.tenant_id, p.idsender, o.iddriver
			FROM informationdeliveries idv
			JOIN packages p ON p.id = idv.idpackage
			LEFT JOIN orders o ON o.id = p.idorder
			WHERE idv.id = $1
		`, reportID).Scan(&pkgTenant, &pkgSender, &orderDriver); err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Reporte no encontrado"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(pkgTenant) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Reporte no encontrado"})
		}
		if middleware.GetUserRole(ctx) == "sender" && middleware.GetSenderID(ctx) != pkgSender {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes consultar reportes de tus paquetes"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !orderDriver.Valid || uint(orderDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes consultar reportes de tus entregas"})
			}
		}
	}

	report, err := h.getPackageReportUC.ExecuteByReportID(middleware.RequestContext(ctx), uint(reportID))
	if err != nil {
		return h.handleError(ctx, err)
	}
	report.PhotoDelivery = h.storageSvc.SignURL(report.PhotoDelivery)
	report.SignatureReceived = h.storageSvc.SignURLPtr(report.SignatureReceived)

	return ctx.JSON(fiber.Map{"data": report})
}

func (h *DeliveryHandler) handleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, delivery.ErrInvalidDeliveryInput), errors.Is(err, delivery.ErrInvalidIncidentInput):
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": err.Error()})
	case errors.Is(err, delivery.ErrPackageAlreadyDelivered), errors.Is(err, delivery.ErrPackageHasIncident):
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "conflict", "message": err.Error()})
	default:
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Reporte no encontrado"})
	}
}

func normalizeIncidentCategory(category string, reason *string) string {
	raw := strings.ToLower(strings.TrimSpace(category))
	if raw == "" && reason != nil {
		raw = strings.ToLower(strings.TrimSpace(*reason))
	}
	switch {
	case strings.Contains(raw, "traffic") || strings.Contains(raw, "tráfico") || strings.Contains(raw, "trafico"):
		return "traffic"
	case strings.Contains(raw, "breakdown") || strings.Contains(raw, "falla") || strings.Contains(raw, "vehic"):
		return "breakdown"
	case strings.Contains(raw, "damage") || strings.Contains(raw, "dañ") || strings.Contains(raw, "dan"):
		return "damaged_package"
	case strings.Contains(raw, "not home") || strings.Contains(raw, "ausente") || strings.Contains(raw, "recipient"):
		return "recipient_not_home"
	case strings.Contains(raw, "address") || strings.Contains(raw, "direcci"):
		return "wrong_address"
	case strings.Contains(raw, "hazard") || strings.Contains(raw, "riesgo"):
		return "road_hazard"
	default:
		return "other"
	}
}

func normalizeSeverity(sev, category string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "low", "medium", "high", "critical":
		return strings.ToLower(strings.TrimSpace(sev))
	}
	switch category {
	case "damaged_package", "breakdown":
		return "high"
	case "road_hazard":
		return "critical"
	case "traffic":
		return "low"
	default:
		return "medium"
	}
}

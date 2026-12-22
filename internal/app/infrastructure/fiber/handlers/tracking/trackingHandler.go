package tracking

import (
	"database/sql"
	"errors"
	"math"
	"protrack-backend/internal/app/application/tracking"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/app/infrastructure/storage"
	jwtSvc "protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type RegisterStopRequest struct {
	OrderID     uint    `json:"order_id"`
	PackageID   *uint   `json:"package_id,omitempty"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	TypeStop    string  `json:"type_stop"`
	Description *string `json:"description"`
	Evidence    *string `json:"evidence"`
}

type UpdateIncidentRequest struct {
	Status          string  `json:"status"`
	ResolutionNotes *string `json:"resolution_notes,omitempty"`
	PackageStatus   *string `json:"package_status,omitempty"`
}

type TrackingHandler struct {
	trackPackageUC     *tracking.TrackPackageUseCase
	registerStopUC     *tracking.RegisterStopUseCase
	listIncidentsUC    *tracking.ListIncidentsUseCase
	listActiveOrdersUC *tracking.ListActiveOrdersUseCase
	db                 *sql.DB
	jwtService         *jwtSvc.JWTService
	storageSvc         *storage.StorageService
	hub                *ws.Hub
}

func NewTrackingHandler(
	trackPackageUC *tracking.TrackPackageUseCase,
	registerStopUC *tracking.RegisterStopUseCase,
	listIncidentsUC *tracking.ListIncidentsUseCase,
	listActiveOrdersUC *tracking.ListActiveOrdersUseCase,
	db *sql.DB,
	jwtService *jwtSvc.JWTService,
	storageSvc *storage.StorageService,
	hub *ws.Hub,
) *TrackingHandler {
	return &TrackingHandler{
		trackPackageUC:     trackPackageUC,
		registerStopUC:     registerStopUC,
		listIncidentsUC:    listIncidentsUC,
		listActiveOrdersUC: listActiveOrdersUC,
		db:                 db,
		jwtService:         jwtService,
		storageSvc:         storageSvc,
		hub:                hub,
	}
}

// TrackPackageByNumber — Portal Público B2C (RN-06 & Ley 1581 privacy compliant)
func (h *TrackingHandler) TrackPackageByNumber(ctx fiber.Ctx) error {
	numPackage := strings.TrimSpace(ctx.Params("num_package"))
	if numPackage == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "missing_parameter",
			"message": "El número de guía es obligatorio",
		})
	}

	if h.db != nil {
		data, err := h.buildRichPublicTracking(ctx, numPackage, 0)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{
					"error":   "package_not_found",
					"message": "No encontramos un paquete con la guía " + numPackage,
				})
			}
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error":   "internal_error",
				"message": "Error consultando el seguimiento del paquete",
			})
		}
		return ctx.JSON(fiber.Map{"data": data})
	}

	response, err := h.trackPackageUC.Execute(ctx.Context(), tracking.TrackPackageInput{NumPackage: &numPackage})
	if err != nil {
		return h.handleError(ctx, err)
	}
	return ctx.JSON(fiber.Map{"data": response})
}

func (h *TrackingHandler) TrackPackageByID(ctx fiber.Ctx) error {
	packageID, err := strconv.ParseUint(ctx.Params("packageId"), 10, 32)
	if err != nil || packageID == 0 {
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
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(pkgTenant) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
		}
		if middleware.GetUserRole(ctx) == "sender" && middleware.GetSenderID(ctx) != pkgSender {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes rastrear tus propios paquetes"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !orderDriver.Valid || uint(orderDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes rastrear paquetes de tus órdenes"})
			}
		}

		data, err := h.buildRichPublicTracking(ctx, "", uint(packageID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found", "message": "Paquete no encontrado"})
			}
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		return ctx.JSON(fiber.Map{"data": data})
	}

	pid := uint(packageID)
	response, err := h.trackPackageUC.Execute(ctx.Context(), tracking.TrackPackageInput{PackageID: &pid})
	if err != nil {
		return h.handleError(ctx, err)
	}
	return ctx.JSON(fiber.Map{"data": response})
}

func (h *TrackingHandler) buildRichPublicTracking(ctx fiber.Ctx, numPackage string, packageID uint) (fiber.Map, error) {
	whereClause := "p.numpackage = $1"
	var arg interface{} = numPackage
	if packageID > 0 {
		whereClause = "p.id = $1"
		arg = packageID
	}

	var (
		pid, tenantID                   uint
		numPkg, status, priority        string
		isFragile                       bool
		weight                          sql.NullFloat64
		createdAt                       time.Time
		estDelivery, deliveredAt        sql.NullTime
		orderID                         sql.NullInt64
		orderStatus, typeService        sql.NullString
		orderAssignedAt, orderStartedAt sql.NullTime
		estDistKm                       sql.NullFloat64
		estDurMin                       sql.NullInt64
		origin, destination             string
		instructions                    sql.NullString
		origLat, origLng                sql.NullFloat64
		destLat, destLng                sql.NullFloat64
		recName, recLast, recPhone      string
		senderName                      string
		podPhoto, podSig, podHash       sql.NullString
		podObs                          sql.NullString
		podAt                           sql.NullTime
	)

	query := `
		SELECT
			p.id, COALESCE(p.tenant_id, 1), p.numpackage, p.status, COALESCE(p.priority, 'normal'),
			p.is_fragile, p.weight, p.created_at, p.estimated_delivery_at, p.delivered_at,
			p.idorder, o.status, o.typeservice, o.assigned_at, o.started_at, o.estimated_distance_km, o.estimated_duration_min,
			a.origin, a.destination, a.delivery_instructions, a.origin_lat, a.origin_lng, a.destination_lat, a.destination_lng,
			r.name, r.lastname, r.phonenumber,
			s.name,
			idv.photo_delivery, idv.signature_received, idv.evidence_hash, idv.observations, idv.delivered_at
		FROM packages p
		JOIN addresspackages a ON a.id = p.idaddresspackage
		JOIN receivers r ON r.id = p.idreceivers
		JOIN senders s ON s.id = p.idsender
		LEFT JOIN orders o ON o.id = p.idorder
		LEFT JOIN informationdeliveries idv ON idv.idpackage = p.id
		WHERE ` + whereClause + `
		LIMIT 1
	`

	err := h.db.QueryRowContext(ctx.Context(), query, arg).Scan(
		&pid, &tenantID, &numPkg, &status, &priority,
		&isFragile, &weight, &createdAt, &estDelivery, &deliveredAt,
		&orderID, &orderStatus, &typeService, &orderAssignedAt, &orderStartedAt, &estDistKm, &estDurMin,
		&origin, &destination, &instructions, &origLat, &origLng, &destLat, &destLng,
		&recName, &recLast, &recPhone,
		&senderName,
		&podPhoto, &podSig, &podHash, &podObs, &podAt,
	)
	if err != nil {
		return nil, err
	}

	// Ley 1581: mask phone in public response, never expose driver PII (RN-06)
	maskedPhone := maskPhone(recPhone)
	maskedReceiver := recName
	if len(recLast) > 0 {
		maskedReceiver += " " + string([]rune(recLast)[0]) + "."
	}

	trackingHistory := make([]fiber.Map, 0)
	stops := make([]fiber.Map, 0)
	var currentLocation fiber.Map
	var wsToken string
	var oidPtr *uint

	if orderID.Valid && orderID.Int64 > 0 {
		oid := uint(orderID.Int64)
		oidPtr = &oid

		if h.jwtService != nil {
			wsToken, _ = h.jwtService.GenerateTrackingToken(oid, tenantID, numPkg)
		}

		rows, err := h.db.QueryContext(ctx.Context(), `
			SELECT ST_Y(location::geometry), ST_X(location::geometry), recorded_at, speed_kmh
			FROM tracks
			WHERE idorder = $1
			ORDER BY recorded_at DESC
			LIMIT 200
		`, oid)
		if err == nil {
			for rows.Next() {
				var lat, lng float64
				var ts time.Time
				var speed sql.NullFloat64
				if err := rows.Scan(&lat, &lng, &ts, &speed); err == nil {
					pt := fiber.Map{
						"latitude":  lat,
						"longitude": lng,
						"timestamp": ts.Format(time.RFC3339),
					}
					if speed.Valid {
						pt["speed_kmh"] = speed.Float64
					}
					trackingHistory = append(trackingHistory, pt)
				}
			}
			_ = rows.Close()
		}
		if len(trackingHistory) > 0 {
			currentLocation = trackingHistory[0]
		}

		stopRows, err := h.db.QueryContext(ctx.Context(), `
			SELECT id, typestop, timestamp, COALESCE(description, ''), ST_Y(stoplocation::geometry), ST_X(stoplocation::geometry)
			FROM deliverystops
			WHERE idorder = $1
			ORDER BY timestamp ASC
		`, oid)
		if err == nil {
			for stopRows.Next() {
				var sid uint
				var tstop, desc string
				var ts time.Time
				var lat, lng float64
				if err := stopRows.Scan(&sid, &tstop, &ts, &desc, &lat, &lng); err == nil {
					stops = append(stops, fiber.Map{
						"id":          sid,
						"type_stop":   tstop,
						"timestamp":   ts.Format(time.RFC3339),
						"description": desc,
						"latitude":    lat,
						"longitude":   lng,
					})
				}
			}
			_ = stopRows.Close()
		}
	}

	// Build rich timeline of milestones
	timeline := []fiber.Map{
		{
			"status":      "pendiente",
			"title":       "Paquete registrado",
			"description": "Recibido desde " + senderName,
			"timestamp":   createdAt.Format(time.RFC3339),
			"completed":   true,
		},
	}
	if orderAssignedAt.Valid {
		timeline = append(timeline, fiber.Map{
			"status":      "asignado",
			"title":       "Orden asignada a flota",
			"description": "Servicio " + typeService.String,
			"timestamp":   orderAssignedAt.Time.Format(time.RFC3339),
			"completed":   true,
		})
	}
	if orderStartedAt.Valid || status == "en camino" || status == "entregado" {
		ts := createdAt
		if orderStartedAt.Valid {
			ts = orderStartedAt.Time
		}
		timeline = append(timeline, fiber.Map{
			"status":      "en camino",
			"title":       "En ruta hacia el destino",
			"description": "Monitoreo GPS activo en tiempo real",
			"timestamp":   ts.Format(time.RFC3339),
			"completed":   true,
		})
	}
	if status == "incidente" {
		timeline = append(timeline, fiber.Map{
			"status":      "incidente",
			"title":       "Novedad operativa reportada",
			"description": podObs.String,
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
			"completed":   true,
		})
	}
	if status == "entregado" {
		ts := time.Now().UTC()
		if deliveredAt.Valid {
			ts = deliveredAt.Time
		} else if podAt.Valid {
			ts = podAt.Time
		}
		timeline = append(timeline, fiber.Map{
			"status":      "entregado",
			"title":       "Paquete entregado",
			"description": "Entrega verificada con prueba fotográfica (POD)",
			"timestamp":   ts.Format(time.RFC3339),
			"completed":   true,
		})
	}

	var pod fiber.Map
	if status == "entregado" && podPhoto.Valid && podPhoto.String != "" {
		pod = fiber.Map{
			"verified":      true,
			"photo_url":     h.storageSvc.SignURL(podPhoto.String),
			"has_signature": podSig.Valid && podSig.String != "",
			"evidence_hash": podHash.String,
			"observation":   podObs.String,
		}
		if podAt.Valid {
			pod["delivered_at"] = podAt.Time.Format(time.RFC3339)
		}
	}

	resp := fiber.Map{
		"package_id":       pid,
		"num_package":      numPkg,
		"order_id":         oidPtr,
		"status":           status,
		"order_status":     orderStatus.String,
		"type_service":     typeService.String,
		"priority":         priority,
		"sender_name":      senderName,
		"origin":           origin,
		"destination":      destination,
		"instructions":     instructions.String,
		"current_location": currentLocation,
		"receiver_name":    maskedReceiver,
		"receiver_phone":   maskedPhone,
		"is_fragile":       isFragile,
		"tracking_history": trackingHistory,
		"stops":            stops,
		"timeline":         timeline,
		"pod":              pod,
		"ws_token":         wsToken,
	}
	if weight.Valid {
		resp["weight"] = weight.Float64
	}
	if origLat.Valid && origLng.Valid {
		resp["origin_coords"] = fiber.Map{"latitude": origLat.Float64, "longitude": origLng.Float64}
	}
	if destLat.Valid && destLng.Valid {
		resp["destination_coords"] = fiber.Map{"latitude": destLat.Float64, "longitude": destLng.Float64}
	}
	if estDelivery.Valid {
		resp["estimated_delivery_at"] = estDelivery.Time.Format(time.RFC3339)
	}
	if estDistKm.Valid {
		resp["estimated_distance_km"] = estDistKm.Float64
	}
	if estDurMin.Valid {
		resp["estimated_duration_min"] = estDurMin.Int64
	}

	return resp, nil
}

// RegisterStop implements CU20, RN-28, RN-29 (Incidente priority = 10 > manual = 1) + WS broadcast.
func (h *TrackingHandler) RegisterStop(ctx fiber.Ctx) error {
	var req RegisterStopRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request", "message": "Cuerpo inválido"})
	}
	if req.OrderID == 0 || math.IsNaN(req.Latitude) || math.IsNaN(req.Longitude) ||
		req.Latitude < -90 || req.Latitude > 90 || req.Longitude < -180 || req.Longitude > 180 ||
		(req.Latitude == 0 && req.Longitude == 0) {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "order_id y coordenadas GPS válidas son obligatorias"})
	}

	validTypes := map[string]bool{
		states.StopRest: true, states.StopPickup: true, states.StopDelivery: true, states.StopIncident: true,
	}
	if !validTypes[req.TypeStop] {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_stop_type", "message": "type_stop debe ser Parada, Recogida, Entrega o Incidente"})
	}

	var evidenceURL *string
	callerTenantID := middleware.GetTenantID(ctx)
	if req.Evidence != nil && strings.TrimSpace(*req.Evidence) != "" {
		if h.storageSvc != nil {
			if obj, err := h.storageSvc.SaveMediaForTenant(callerTenantID, *req.Evidence, "stops"); err == nil {
				evidenceURL = &obj.URL
			}
		} else {
			evidenceURL = req.Evidence
		}
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var orderStatus string
	var tenantID uint
	var driverID sql.NullInt64
	if err := tx.QueryRowContext(ctx.Context(), `
		SELECT status, tenant_id, iddriver FROM orders WHERE id = $1
	`, req.OrderID).Scan(&orderStatus, &tenantID, &driverID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
		}
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	if !middleware.GetScope(ctx).CanAccessTenant(tenantID) {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
	}

	if middleware.GetUserRole(ctx) == "driver" {
		did := middleware.GetDriverID(ctx)
		if did == nil || !driverID.Valid || uint(driverID.Int64) != *did {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes registrar paradas en tus órdenes"})
		}
	}
	if states.IsOrderTerminal(orderStatus) {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "order_closed", "message": "No se pueden registrar paradas en una orden finalizada"})
	}

	priority := 1
	if req.TypeStop == states.StopIncident {
		priority = 10 // RN-29
	}

	var stopID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO deliverystops (tenant_id, stoplocation, typestop, timestamp, description, evidence, priority, idorder, idpackage)
		VALUES ($1, ST_SetSRID(ST_MakePoint($2, $3), 4326)::geography, $4, CURRENT_TIMESTAMP, $5, $6, $7, $8, $9)
		RETURNING id
	`, tenantID, req.Longitude, req.Latitude, req.TypeStop, req.Description, evidenceURL, priority, req.OrderID, req.PackageID).Scan(&stopID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "stop_insert_failed"})
	}

	// Mirror track point
	_, _ = tx.ExecContext(ctx.Context(), `
		INSERT INTO tracks (tenant_id, timestamp, recorded_at, location, idorder)
		VALUES ($1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, ST_SetSRID(ST_MakePoint($2, $3), 4326)::geography, $4)
	`, tenantID, req.Longitude, req.Latitude, req.OrderID)

	// If stop is an Incident, also insert into unified incidents table
	if req.TypeStop == states.StopIncident {
		desc := "Incidente registrado desde parada en ruta"
		if req.Description != nil && strings.TrimSpace(*req.Description) != "" {
			desc = strings.TrimSpace(*req.Description)
		}
		var didArg interface{}
		if driverID.Valid {
			didArg = uint(driverID.Int64)
		}
		_, _ = tx.ExecContext(ctx.Context(), `
			INSERT INTO incidents (tenant_id, idorder, idpackage, iddriver, idstop, category, severity, status, description, evidence_url, latitude, longitude)
			VALUES ($1, $2, $3, $4, $5, 'other', 'medium', 'abierto', $6, $7, $8, $9)
		`, tenantID, req.OrderID, req.PackageID, didArg, stopID, desc, evidenceURL, req.Latitude, req.Longitude)
	}

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	if h.hub != nil {
		h.hub.BroadcastToOrderInTenant(ws.WebSocketMessage{
			Type: "track_update",
			Payload: fiber.Map{
				"order_id":  req.OrderID,
				"latitude":  req.Latitude,
				"longitude": req.Longitude,
				"stop_type": req.TypeStop,
				"timestamp": time.Now().UTC().Format(time.RFC3339),
			},
		}, req.OrderID, tenantID)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Parada registrada correctamente",
		"data": fiber.Map{
			"stop_id":   stopID,
			"order_id":  req.OrderID,
			"type_stop": req.TypeStop,
			"priority":  priority,
			"latitude":  req.Latitude,
			"longitude": req.Longitude,
		},
	})
}

// ListIncidents queries the native unified incidents table (Horizon 1) with real status filtering & counts.
func (h *TrackingHandler) ListIncidents(ctx fiber.Ctx) error {
	tenantID, isGlobal := middleware.FilterTenantID(ctx)
	statusParam := strings.ToLower(strings.TrimSpace(ctx.Query("status")))
	switch statusParam {
	case "abierto":
		statusParam = states.IncidentOpen
	case "en progreso", "en_progreso":
		statusParam = states.IncidentInProgress
	case "cerrado":
		statusParam = states.IncidentClosed
	case "all", "todos":
		statusParam = ""
	}
	category := strings.TrimSpace(ctx.Query("category"))
	search := strings.TrimSpace(ctx.Query("search"))

	var driverID uint
	if middleware.GetUserRole(ctx) == "driver" {
		if did := middleware.GetDriverID(ctx); did != nil {
			driverID = *did
		}
	} else if dStr := ctx.Query("driver_id"); dStr != "" {
		if v, err := strconv.ParseUint(dStr, 10, 32); err == nil {
			driverID = uint(v)
		}
	}

	var orderID uint
	if oStr := ctx.Query("order_id"); oStr != "" {
		if v, err := strconv.ParseUint(oStr, 10, 32); err == nil {
			orderID = uint(v)
		}
	}

	limit := 50
	if l, err := strconv.Atoi(ctx.Query("limit")); err == nil && l > 0 && l <= 200 {
		limit = l
	}
	offset := 0
	if o, err := strconv.Atoi(ctx.Query("offset")); err == nil && o >= 0 {
		offset = o
	}

	// Summary counts across all statuses for accurate dashboard cards
	var totalAll, openCount, inProgCount, closedCount int
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'abierto'),
			COUNT(*) FILTER (WHERE status = 'en_progreso'),
			COUNT(*) FILTER (WHERE status = 'cerrado')
		FROM incidents
		WHERE ($1::boolean = true OR tenant_id = $2)
		  AND ($3 = 0 OR iddriver = $3)
	`, isGlobal, tenantID, driverID).Scan(&totalAll, &openCount, &inProgCount, &closedCount)

	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT
			i.id, i.idorder, i.idpackage, COALESCE(p.numpackage, ''),
			i.iddriver, COALESCE(u.name || ' ' || u.lastname, 'Sin conductor'),
			i.category, i.severity, i.status, i.description,
			COALESCE(i.evidence_url, ''), COALESCE(i.evidence_hash, ''),
			COALESCE(i.latitude, 0), COALESCE(i.longitude, 0),
			COALESCE(i.resolution_notes, ''), i.resolved_at, i.created_at, i.updated_at
		FROM incidents i
		LEFT JOIN packages p ON p.id = i.idpackage
		LEFT JOIN drivers d ON d.id = i.iddriver
		LEFT JOIN users u ON u.id = d.iduser
		WHERE ($1::boolean = true OR i.tenant_id = $2)
		  AND ($3 = '' OR i.status = $3)
		  AND ($4 = '' OR i.category = $4)
		  AND ($5 = 0 OR i.iddriver = $5)
		  AND ($6 = 0 OR i.idorder = $6)
		  AND ($7 = '' OR i.description ILIKE '%' || $7 || '%' OR COALESCE(p.numpackage, '') ILIKE '%' || $7 || '%' OR COALESCE(u.name || ' ' || u.lastname, '') ILIKE '%' || $7 || '%')
		ORDER BY i.created_at DESC, i.id DESC
		LIMIT $8 OFFSET $9
	`, isGlobal, tenantID, statusParam, category, driverID, orderID, search, limit, offset)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error", "message": "Error listando incidentes"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var (
			id, oid                                           uint
			pid, did                                          sql.NullInt64
			numPkg, driverName, cat, sev, st, desc, ev, ehash string
			resNotes                                          string
			lat, lng                                          float64
			resolvedAt                                        sql.NullTime
			createdAt, updatedAt                              time.Time
		)
		if err := rows.Scan(
			&id, &oid, &pid, &numPkg, &did, &driverName,
			&cat, &sev, &st, &desc, &ev, &ehash, &lat, &lng,
			&resNotes, &resolvedAt, &createdAt, &updatedAt,
		); err != nil {
			continue
		}
		signedEv := h.storageSvc.SignURL(ev)
		item := fiber.Map{
			"id":               id,
			"order_id":         oid,
			"num_package":      numPkg,
			"driver_name":      driverName,
			"category":         cat,
			"severity":         sev,
			"status":           states.IncidentStatusLabel(st),
			"status_code":      st,
			"description":      desc,
			"evidence":         signedEv,
			"evidence_url":     signedEv,
			"evidence_hash":    ehash,
			"latitude":         lat,
			"longitude":        lng,
			"location":         fiber.Map{"latitude": lat, "longitude": lng},
			"resolution_notes": resNotes,
			"timestamp":        createdAt.Format(time.RFC3339),
			"created_at":       createdAt.Format(time.RFC3339),
			"updated_at":       updatedAt.Format(time.RFC3339),
		}
		if pid.Valid {
			item["package_id"] = uint(pid.Int64)
		}
		if did.Valid {
			item["driver_id"] = uint(did.Int64)
		}
		if resolvedAt.Valid {
			item["resolved_at"] = resolvedAt.Time.Format(time.RFC3339)
		}
		list = append(list, item)
	}

	return ctx.JSON(fiber.Map{
		"data":  list,
		"count": len(list),
		"summary": fiber.Map{
			"total":       totalAll,
			"abierto":     openCount,
			"en_progreso": inProgCount,
			"cerrado":     closedCount,
		},
	})
}

func (h *TrackingHandler) GetIncidentByID(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}

	var (
		oid                                               uint
		pid, did                                          sql.NullInt64
		numPkg, driverName, cat, sev, st, desc, ev, ehash string
		resNotes                                          string
		lat, lng                                          float64
		resolvedAt                                        sql.NullTime
		createdAt, updatedAt                              time.Time
	)
	tid, isGlobal := middleware.FilterTenantID(ctx)
	var incidentDriver sql.NullInt64
	err = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			i.idorder, i.idpackage, COALESCE(p.numpackage, ''),
			i.iddriver, COALESCE(u.name || ' ' || u.lastname, 'Sin conductor'),
			i.category, i.severity, i.status, i.description,
			COALESCE(i.evidence_url, ''), COALESCE(i.evidence_hash, ''),
			COALESCE(i.latitude, 0), COALESCE(i.longitude, 0),
			COALESCE(i.resolution_notes, ''), i.resolved_at, i.created_at, i.updated_at
		FROM incidents i
		LEFT JOIN packages p ON p.id = i.idpackage
		LEFT JOIN drivers d ON d.id = i.iddriver
		LEFT JOIN users u ON u.id = d.iduser
		WHERE i.id = $1 AND ($2::boolean = true OR i.tenant_id = $3)
	`, id, isGlobal, tid).Scan(
		&oid, &pid, &numPkg, &did, &driverName,
		&cat, &sev, &st, &desc, &ev, &ehash, &lat, &lng,
		&resNotes, &resolvedAt, &createdAt, &updatedAt,
	)
	incidentDriver = did
	if middleware.GetUserRole(ctx) == "driver" {
		callerDid := middleware.GetDriverID(ctx)
		if callerDid == nil || !incidentDriver.Valid || uint(incidentDriver.Int64) != *callerDid {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes ver tus propios incidentes"})
		}
	}
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Incidente no encontrado"})
	}

	signedEv := h.storageSvc.SignURL(ev)
	data := fiber.Map{
		"id":               id,
		"order_id":         oid,
		"num_package":      numPkg,
		"driver_name":      driverName,
		"category":         cat,
		"severity":         sev,
		"status":           states.IncidentStatusLabel(st),
		"status_code":      st,
		"description":      desc,
		"evidence":         signedEv,
		"evidence_url":     signedEv,
		"evidence_hash":    ehash,
		"location":         fiber.Map{"latitude": lat, "longitude": lng},
		"resolution_notes": resNotes,
		"created_at":       createdAt.Format(time.RFC3339),
		"updated_at":       updatedAt.Format(time.RFC3339),
	}
	if pid.Valid {
		data["package_id"] = uint(pid.Int64)
	}
	if did.Valid {
		data["driver_id"] = uint(did.Int64)
	}
	if resolvedAt.Valid {
		data["resolved_at"] = resolvedAt.Time.Format(time.RFC3339)
	}
	return ctx.JSON(fiber.Map{"data": data})
}

// UpdateIncidentStatus resolves or progresses an incident (Abierto -> En Progreso -> Cerrado).
func (h *TrackingHandler) UpdateIncidentStatus(ctx fiber.Ctx) error {
	id, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || id == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}

	var req UpdateIncidentRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	statusCode := strings.ToLower(strings.TrimSpace(req.Status))
	switch statusCode {
	case "abierto":
		statusCode = states.IncidentOpen
	case "en progreso", "en_progreso":
		statusCode = states.IncidentInProgress
	case "cerrado":
		statusCode = states.IncidentClosed
	default:
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_status",
			"message": "El estado debe ser Abierto, En Progreso o Cerrado",
		})
	}

	userID := middleware.GetUserID(ctx)
	tid, isGlobal := middleware.FilterTenantID(ctx)
	var pkgID sql.NullInt64
	var incTenantID uint
	err = h.db.QueryRowContext(ctx.Context(), `
		UPDATE incidents
		SET status = $1::text,
		    resolution_notes = COALESCE($2::text, resolution_notes),
		    resolved_by = CASE WHEN $1::text = 'cerrado' THEN $3::bigint ELSE resolved_by END,
		    resolved_at = CASE WHEN $1::text = 'cerrado' THEN CURRENT_TIMESTAMP ELSE NULL END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $4 AND ($5::boolean = true OR tenant_id = $6)
		RETURNING idpackage, tenant_id
	`, statusCode, req.ResolutionNotes, userID, id, isGlobal, tid).Scan(&pkgID, &incTenantID)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Incidente no encontrado"})
	}

	// Optional package recovery upon closing incident (e.g. re-route to 'en camino')
	if statusCode == states.IncidentClosed && pkgID.Valid && req.PackageStatus != nil {
		ps := strings.ToLower(strings.TrimSpace(*req.PackageStatus))
		if ps == "en camino" || ps == "pendiente" || ps == "cancelado" {
			_, _ = h.db.ExecContext(ctx.Context(), `
				UPDATE packages SET status = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND tenant_id = $3 AND status = 'incidente'
			`, ps, pkgID.Int64, incTenantID)
		}
	}

	return ctx.JSON(fiber.Map{
		"message":     "Incidente actualizado correctamente",
		"id":          id,
		"status":      states.IncidentStatusLabel(statusCode),
		"status_code": statusCode,
	})
}

func (h *TrackingHandler) ListActiveOrders(ctx fiber.Ctx) error {
	tenantID, isGlobal := middleware.FilterTenantID(ctx)
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT
			o.id, o.status, o.typeservice, o.create_at, o.assigned_at,
			o.estimated_distance_km, o.estimated_duration_min,
			d.id, u.name || ' ' || u.lastname, d.phonenumber,
			COALESCE(v.plate, ''), COALESCE(v.vehicletype, ''),
			o.tenant_id,
            EXISTS(SELECT 1 FROM tracking_sessions s WHERE s.order_id=o.id AND s.tenant_id=o.tenant_id AND s.driver_id=o.iddriver AND s.revoked_at IS NULL AND s.expires_at>now() AND s.last_seen_at>now()-interval '90 seconds'),
            (SELECT COUNT(*) FROM packages p WHERE p.idorder = o.id) AS total_packages,
			(SELECT COUNT(*) FROM packages p WHERE p.idorder = o.id AND p.status = 'entregado') AS delivered_packages
		FROM orders o
		LEFT JOIN drivers d ON d.id = o.iddriver
		LEFT JOIN users u ON u.id = d.iduser
		LEFT JOIN vehicles v ON v.id = o.idvehicle
		WHERE ($1::boolean = true OR o.tenant_id = $2) AND o.status IN ('asignada', 'en camino', 'incidente')
		ORDER BY o.id DESC
	`, isGlobal, tenantID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	orders := map[uint]uint{}
	list := make([]fiber.Map, 0)
	for rows.Next() {
		var (
			oid                      uint
			status, typeService      string
			createAt                 time.Time
			assignedAt               sql.NullTime
			estDist                  sql.NullFloat64
			estDur                   sql.NullInt64
			did                      sql.NullInt64
			driverName, driverPhone  sql.NullString
			plate, vtype             string
			tenant                   uint
			deviceOnline             bool
			totalPkgs, deliveredPkgs int
		)
		if err := rows.Scan(
			&oid, &status, &typeService, &createAt, &assignedAt, &estDist, &estDur,
			&did, &driverName, &driverPhone, &plate, &vtype,
			&tenant, &deviceOnline, &totalPkgs, &deliveredPkgs,
		); err != nil {
			continue
		}

		item := fiber.Map{
			"order_id":           oid,
			"status":             status,
			"type_service":       typeService,
			"driver_id":          uint(did.Int64),
			"driver_name":        driverName.String,
			"driver_phone":       driverPhone.String,
			"vehicle_plate":      plate,
			"vehicle_type":       vtype,
			"total_packages":     totalPkgs,
			"delivered_packages": deliveredPkgs,
			"created_at":         createAt.Format(time.RFC3339),
		}
		item["device_online"] = deviceOnline
		orders[oid] = tenant
		if estDist.Valid {
			item["estimated_distance_km"] = estDist.Float64
		}
		if estDur.Valid {
			item["estimated_duration_min"] = estDur.Int64
		}
		list = append(list, item)
	}

	if rows.Err() != nil {
		return ctx.SendStatus(503)
	}
	locations, err := h.hub.Locations(ctx.Context(), orders)
	if err != nil {
		return ctx.SendStatus(503)
	}
	for _, item := range list {
		if p, ok := locations[item["order_id"].(uint)]; ok {
			item["last_location"] = p
			item["speed_kmh"] = p.Speed
			item["gps_online"] = time.Since(p.At) < 90*time.Second
		}
	}
	return ctx.JSON(fiber.Map{
		"data":  list,
		"count": len(list),
	})
}

func (h *TrackingHandler) handleError(ctx fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, tracking.ErrInvalidTrackingInput), errors.Is(err, tracking.ErrInvalidStopInput), errors.Is(err, tracking.ErrInvalidStopType):
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": err.Error()})
	case errors.Is(err, tracking.ErrUnauthorizedAccess):
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": err.Error()})
	case errors.Is(err, tracking.ErrOrderNotFound), errors.Is(err, repository.ErrPackageNotFound):
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": err.Error()})
	case errors.Is(err, tracking.ErrOrderNotInProgress):
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "conflict", "message": err.Error()})
	default:
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error", "message": "Error procesando solicitud de trazabilidad"})
	}
}

func maskPhone(phone string) string {
	clean := strings.TrimSpace(phone)
	if len(clean) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(clean)-4) + clean[len(clean)-4:]
}

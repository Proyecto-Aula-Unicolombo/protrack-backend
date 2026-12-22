package tracksHandlers

import (
	"database/sql"
	"errors"
	"math"
	"protrack-backend/internal/app/application/tracks"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/middleware"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

type TrackHandler struct {
	registerUC                *tracks.TrackRegisterUseCase
	getOrderTracksUC          *tracks.GetOrderTracksUseCase
	getActiveDriversLocations *tracks.GetActiveDriversLocationsUseCase
	hub                       *ws.Hub
	db                        *sql.DB
}

func NewTrackHandler(
	registerUC *tracks.TrackRegisterUseCase,
	getOrderTracksUC *tracks.GetOrderTracksUseCase,
	getActiveDriversLocations *tracks.GetActiveDriversLocationsUseCase,
	hub *ws.Hub,
	db ...*sql.DB,
) *TrackHandler {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &TrackHandler{
		registerUC:                registerUC,
		getOrderTracksUC:          getOrderTracksUC,
		getActiveDriversLocations: getActiveDriversLocations,
		hub:                       hub,
		db:                        conn,
	}
}

type TrackRegisterRequest struct {
	OrderID     *uint    `json:"order_id"`
	Latitude    *float64 `json:"latitude"`
	Longitude   *float64 `json:"longitude"`
	Timestamp   *string  `json:"timestamp,omitempty"`
	RecordedAt  *string  `json:"recorded_at,omitempty"`
	AccuracyM   *float64 `json:"accuracy_m,omitempty"`
	SpeedKmh    *float64 `json:"speed_kmh,omitempty"`
	Heading     *float64 `json:"heading,omitempty"`
	IsSimulated bool     `json:"is_simulated,omitempty"`
}

type TrackRegisterResponse struct {
	OrderID     uint     `json:"order_id"`
	DriverID    *uint    `json:"driver_id,omitempty"`
	DriverName  string   `json:"driver_name,omitempty"`
	OrderStatus string   `json:"order_status,omitempty"`
	Latitude    float64  `json:"latitude"`
	Longitude   float64  `json:"longitude"`
	SpeedKmh    *float64 `json:"speed_kmh,omitempty"`
	Timestamp   string   `json:"timestamp"`
	RecordedAt  string   `json:"recorded_at"`
	TrackID     uint     `json:"track_id"`
}

func (h *TrackHandler) RegisterTrack(ctx fiber.Ctx) error {
	var req TrackRegisterRequest
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Failed to parse request body",
		})
	}
	if req.OrderID == nil || *req.OrderID == 0 || req.Latitude == nil || req.Longitude == nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "order_id, latitude y longitude son obligatorios",
		})
	}

	// RN-26: Reject simulated / mock GPS locations
	if req.IsSimulated {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "simulated_location_rejected",
			"message": "Ubicación GPS simulada rechazada por política antifraude (RN-26)",
		})
	}

	// RN-26: Strict WGS84 coordinate bounds validation
	lat, lng := *req.Latitude, *req.Longitude
	if math.IsNaN(lat) || math.IsNaN(lng) || lat < -90 || lat > 90 || lng < -180 || lng > 180 || (lat == 0 && lng == 0) {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_coordinates",
			"message": "Coordenadas GPS fuera de rango WGS84 [-90..90, -180..180]",
		})
	}

	recordedAt := time.Now().UTC()
	tsStr := ""
	if req.RecordedAt != nil && *req.RecordedAt != "" {
		tsStr = *req.RecordedAt
	} else if req.Timestamp != nil && *req.Timestamp != "" {
		tsStr = *req.Timestamp
	}
	if tsStr != "" {
		if parsed, err := time.Parse(time.RFC3339, tsStr); err == nil {
			recordedAt = parsed
		}
	}

	if recordedAt.After(time.Now().Add(time.Minute)) {
		return ctx.SendStatus(400)
	}
	var (
		orderStatus string
		tenantID    uint = 1
		driverID    *uint
		driverName  string
		trackID     uint
	)

	if h.db != nil {
		var did sql.NullInt64
		var dName, dLast sql.NullString
		err := h.db.QueryRowContext(ctx.Context(), `
			SELECT o.status, o.tenant_id, o.iddriver, u.name, u.lastname
			FROM orders o
			LEFT JOIN drivers d ON d.id = o.iddriver
			LEFT JOIN users u ON u.id = d.iduser
			WHERE o.id = $1
		`, *req.OrderID).Scan(&orderStatus, &tenantID, &did, &dName, &dLast)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
			}
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(tenantID) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found", "message": "Orden no encontrada"})
		}

		if did.Valid {
			v := uint(did.Int64)
			driverID = &v
			driverName = dName.String + " " + dLast.String
		}

		// RN-05 & RN-26: Drivers may only register telemetry for their own assigned orders
		if middleware.GetUserRole(ctx) == "driver" {
			callerDid := middleware.GetDriverID(ctx)
			if callerDid == nil || driverID == nil || *callerDid != *driverID {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error":   "forbidden",
					"message": "Solo puedes enviar telemetría GPS de tus propias órdenes",
				})
			}
		}

		if states.IsOrderTerminal(orderStatus) {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "order_closed",
				"message": "No se puede registrar GPS en una orden finalizada o cancelada",
			})
		}

		// Insert GPS track preserving client recorded_at timestamp + tenant_id
		err = h.db.QueryRowContext(ctx.Context(), `
			INSERT INTO tracks (tenant_id, timestamp, recorded_at, location, accuracy_m, speed_kmh, heading, is_simulated, idorder)
			VALUES ($1, CURRENT_TIMESTAMP, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326)::geography, $5, $6, $7, $8, $9)
			RETURNING id
		`, tenantID, recordedAt, lng, lat, req.AccuracyM, req.SpeedKmh, req.Heading, req.IsSimulated, *req.OrderID).Scan(&trackID)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "track_insert_failed", "message": "No se pudo guardar el registro GPS"})
		}

		// Auto-transition 'asignada' -> 'en camino' in Go when first GPS track arrives
		if orderStatus == states.OrderAssigned {
			_, _ = h.db.ExecContext(ctx.Context(), `
				UPDATE orders SET status = 'en camino', started_at = COALESCE(started_at, CURRENT_TIMESTAMP) WHERE id = $1
			`, *req.OrderID)
			_, _ = h.db.ExecContext(ctx.Context(), `
				UPDATE packages SET status = 'en camino', updated_at = CURRENT_TIMESTAMP WHERE idorder = $1 AND status = 'asignado'
			`, *req.OrderID)
			orderStatus = states.OrderInTransit
		}
	} else {
		trackOutput, err := h.registerUC.Execute(ctx.Context(), &tracks.TrackRegisterInput{
			OrderID:   *req.OrderID,
			Latitude:  lat,
			Longitude: lng,
		})
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_server_error", "message": "No se pudo crear el track"})
		}
		trackID = trackOutput.TrackID
	}

	resp := TrackRegisterResponse{
		OrderID:     *req.OrderID,
		DriverID:    driverID,
		DriverName:  driverName,
		OrderStatus: orderStatus,
		Latitude:    lat,
		Longitude:   lng,
		SpeedKmh:    req.SpeedKmh,
		Timestamp:   recordedAt.UTC().Format(time.RFC3339Nano),
		RecordedAt:  recordedAt.UTC().Format(time.RFC3339Nano),
		TrackID:     trackID,
	}

	// Only broadcast as live marker if recorded within last 5 minutes (avoid jumping markers backward during old offline replays)
	if h.hub != nil && time.Since(recordedAt) < 5*time.Minute {
		h.hub.BroadcastToOrderInTenant(ws.WebSocketMessage{
			Type:    "track_update",
			Payload: resp,
		}, *req.OrderID, tenantID)
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Ubicación GPS registrada correctamente",
		"data":    resp,
	})
}

func (h *TrackHandler) GetOrderTracks(ctx fiber.Ctx) error {
	orderID, err := strconv.ParseUint(ctx.Params("orderId"), 10, 32)
	if err != nil || orderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_order_id", "message": "Order ID inválido"})
	}

	var limit *int
	if limitStr := ctx.Query("limit"); limitStr != "" {
		if limitInt, err := strconv.Atoi(limitStr); err == nil && limitInt > 0 {
			limit = &limitInt
		}
	}

	if h.db != nil {
		var orderTenant uint
		var orderDriver sql.NullInt64
		if err := h.db.QueryRowContext(ctx.Context(), `SELECT tenant_id, iddriver FROM orders WHERE id = $1`, orderID).Scan(&orderTenant, &orderDriver); err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Orden no encontrada"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(orderTenant) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Orden no encontrada"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !orderDriver.Valid || uint(orderDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden", "message": "Solo puedes consultar tracks de tus órdenes"})
			}
		}
	}

	output, err := h.getOrderTracksUC.Execute(middleware.RequestContext(ctx), tracks.GetOrderTracksInput{
		OrderID: uint(orderID),
		Limit:   limit,
	})
	if err != nil {
		switch {
		case errors.Is(err, tracks.ErrOrderNotFound):
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found", "message": "Orden no encontrada"})
		case errors.Is(err, tracks.ErrNoTracksFound):
			return ctx.JSON(fiber.Map{"data": fiber.Map{"order_id": orderID, "tracks": []interface{}{}}})
		default:
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error", "message": "Error consultando historial GPS"})
		}
	}

	return ctx.JSON(fiber.Map{"data": output})
}

func (h *TrackHandler) GetActiveDriversLocations(ctx fiber.Ctx) error {
	if h.db != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		rows, err := h.db.QueryContext(ctx.Context(), `
			SELECT
				o.id AS order_id,
				o.status,
				o.typeservice,
				d.id AS driver_id,
				u.name || ' ' || u.lastname AS driver_name,
				COALESCE(v.plate, '') AS vehicle_plate,
				COALESCE(v.vehicletype, '') AS vehicle_type,
				ST_Y(t.location::geometry) AS lat,
				ST_X(t.location::geometry) AS lng,
				t.speed_kmh,
				t.recorded_at
			FROM orders o
			JOIN drivers d ON d.id = o.iddriver
			JOIN users u ON u.id = d.iduser
			LEFT JOIN vehicles v ON v.id = o.idvehicle
			LEFT JOIN LATERAL (
				SELECT location, speed_kmh, recorded_at
				FROM tracks
				WHERE idorder = o.id
				ORDER BY recorded_at DESC
				LIMIT 1
			) t ON true
			WHERE o.status IN ('asignada', 'en camino', 'incidente')
			  AND ($1::boolean = true OR o.tenant_id = $2)
			ORDER BY o.id DESC
		`, isGlobal, tid)
		if err == nil {
			defer rows.Close()
			list := make([]fiber.Map, 0)
			for rows.Next() {
				var oid, did uint
				var status, tsvc, dname, plate, vtype string
				var lat, lng, speed sql.NullFloat64
				var recAt sql.NullTime
				if err := rows.Scan(&oid, &status, &tsvc, &did, &dname, &plate, &vtype, &lat, &lng, &speed, &recAt); err == nil {
					item := fiber.Map{
						"order_id":      oid,
						"status":        status,
						"type_service":  tsvc,
						"driver_id":     did,
						"driver_name":   dname,
						"vehicle_plate": plate,
						"vehicle_type":  vtype,
					}
					if lat.Valid && lng.Valid {
						item["location"] = fiber.Map{
							"latitude":  lat.Float64,
							"longitude": lng.Float64,
							"timestamp": recAt.Time.Format(time.RFC3339),
						}
					}
					if speed.Valid {
						item["speed_kmh"] = speed.Float64
					}
					list = append(list, item)
				}
			}
			return ctx.JSON(fiber.Map{"data": list, "count": len(list)})
		}
	}

	output, err := h.getActiveDriversLocations.Execute(ctx.Context())
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
	}
	return ctx.JSON(fiber.Map{"data": output})
}

package routing

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/middleware"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type Waypoint struct {
	ID       uint    `json:"id,omitempty"`
	Label    string  `json:"label,omitempty"`
	Lat      float64 `json:"latitude"`
	Lng      float64 `json:"longitude"`
	Priority string  `json:"priority,omitempty"`
	WeightKg float64 `json:"weight_kg,omitempty"`
}

type OptimizeRouteRequest struct {
	Origin    Waypoint   `json:"origin"`
	Waypoints []Waypoint `json:"waypoints"`
	VehicleID *uint      `json:"vehicle_id,omitempty"`
}

type RoutingHandler struct {
	db         *sql.DB
	mapsCfg    config.MapsConfig
	httpClient *http.Client
	geomCache  *routeGeometryCache
}

func NewRoutingHandler(db *sql.DB, mapsCfg config.MapsConfig) *RoutingHandler {
	return &RoutingHandler{
		db:      db,
		mapsCfg: mapsCfg,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		geomCache: newRouteGeometryCache(),
	}
}

// OptimizeRoute implements Horizonte 2 CVRP/VRPTW heuristic (priority-weighted Nearest-Neighbor + 2-opt)
// with vehicle capacity check and real road geometry from OSRM (fallback Haversine).
func (h *RoutingHandler) OptimizeRoute(ctx fiber.Ctx) error {
	var req OptimizeRouteRequest
	if err := ctx.Bind().Body(&req); err != nil || len(req.Waypoints) == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Se requiere origin y al menos un waypoint",
		})
	}

	var capacityWarning string
	totalWeight := 0.0
	for _, w := range req.Waypoints {
		totalWeight += w.WeightKg
	}
	if req.VehicleID != nil && *req.VehicleID > 0 && h.db != nil {
		tid, isGlobal := middleware.FilterTenantID(ctx)
		var capKg float64
		if err := h.db.QueryRow(`SELECT COALESCE(capacity_kg, 500) FROM vehicles WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)`, *req.VehicleID, isGlobal, tid).Scan(&capKg); err == nil {
			if totalWeight > capKg {
				capacityWarning = fmt.Sprintf("Peso total (%.1f kg) excede la capacidad del vehículo (%.1f kg)", totalWeight, capKg)
			}
		}
	}

	ordered := optimizeNearestNeighbor2Opt(req.Origin, req.Waypoints)

	// Calculate total road distance & ETA (try OSRM first, graceful fallback to Haversine * 1.3 urban factor)
	distKm, durMin, geometry := h.fetchOSRMRoute(req.Origin, ordered)
	if distKm == 0 {
		distKm, geometry = computeHaversineRoute(req.Origin, ordered)
		durMin = int(math.Ceil((distKm / 26.0) * 60.0)) // 26 km/h urban Cartagena average speed
	}

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"origin":                 req.Origin,
			"ordered_waypoints":      ordered,
			"total_distance_km":      math.Round(distKm*100) / 100,
			"estimated_duration_min": durMin,
			"total_weight_kg":        math.Round(totalWeight*100) / 100,
			"capacity_warning":       capacityWarning,
			"polyline":               geometry,
		},
	})
}

// GetOrderETA calculates live distance covered, avg speed, and dynamic ETA for an order (Horizonte 2).
func (h *RoutingHandler) GetOrderETA(ctx fiber.Ctx) error {
	orderID, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || orderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}

	var (
		orderTenant uint
		orderDriver sql.NullInt64
		orderStatus string
	)
	if h.db != nil {
		if err := h.db.QueryRowContext(ctx.Context(), `SELECT tenant_id, iddriver, status FROM orders WHERE id = $1`, orderID).Scan(&orderTenant, &orderDriver, &orderStatus); err != nil {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found"})
		}
		if !middleware.GetScope(ctx).CanAccessTenant(orderTenant) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "order_not_found"})
		}
		if middleware.GetUserRole(ctx) == "driver" {
			did := middleware.GetDriverID(ctx)
			if did == nil || !orderDriver.Valid || uint(orderDriver.Int64) != *did {
				return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden"})
			}
		}
	}

	// Reuse snapped OSRM road geometry & cache for accurate street distance/ETA when available.
	if h.db != nil {
		if geom, err := h.computeOrderGeometry(ctx.Context(), uint(orderID), orderStatus, false); err == nil && geom != nil {
			return ctx.JSON(fiber.Map{
				"data": fiber.Map{
					"order_id":            orderID,
					"track_points_count":  geom.RawPointsCount,
					"distance_covered_km": geom.DistanceCoveredKm,
					"remaining_km":        geom.RemainingKm,
					"avg_speed_kmh":       geom.AvgSpeedKmh,
					"eta_minutes":         geom.ETAMinutes,
					"estimated_arrival":   geom.EstimatedArrival,
					"source":              geom.RemainingSource,
				},
			})
		}
	}

	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT ST_Y(location::geometry), ST_X(location::geometry), recorded_at, COALESCE(speed_kmh, 0)
		FROM tracks
		WHERE idorder = $1
		ORDER BY recorded_at ASC
	`, orderID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	type pt struct {
		lat, lng, speed float64
		ts              time.Time
	}
	var pts []pt
	for rows.Next() {
		var p pt
		if rows.Scan(&p.lat, &p.lng, &p.ts, &p.speed) == nil {
			pts = append(pts, p)
		}
	}

	distanceCoveredKm := 0.0
	for i := 1; i < len(pts); i++ {
		distanceCoveredKm += haversineKm(pts[i-1].lat, pts[i-1].lng, pts[i].lat, pts[i].lng)
	}

	avgSpeedKmh := 26.0
	if len(pts) >= 2 {
		elapsedHrs := pts[len(pts)-1].ts.Sub(pts[0].ts).Hours()
		if elapsedHrs > 0.01 && distanceCoveredKm > 0.05 {
			calcSpeed := distanceCoveredKm / elapsedHrs
			if calcSpeed >= 5 && calcSpeed <= 110 {
				avgSpeedKmh = calcSpeed
			}
		}
	}

	// Remaining distance to first undelivered package destination coordinates
	remainingKm := 0.0
	var destLat, destLng sql.NullFloat64
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT a.destination_lat, a.destination_lng
		FROM packages p
		JOIN addresspackages a ON a.id = p.idaddresspackage
		WHERE p.idorder = $1 AND p.status NOT IN ('entregado', 'cancelado')
		  AND a.destination_lat IS NOT NULL AND a.destination_lng IS NOT NULL
		ORDER BY p.id ASC
		LIMIT 1
	`, orderID).Scan(&destLat, &destLng)

	if len(pts) > 0 && destLat.Valid && destLng.Valid {
		last := pts[len(pts)-1]
		remainingKm = haversineKm(last.lat, last.lng, destLat.Float64, destLng.Float64) * 1.25
	}

	etaMinutes := int(math.Ceil((remainingKm / avgSpeedKmh) * 60.0))
	etaTimestamp := time.Now().UTC().Add(time.Duration(etaMinutes) * time.Minute)

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"order_id":            orderID,
			"track_points_count":  len(pts),
			"distance_covered_km": math.Round(distanceCoveredKm*100) / 100,
			"remaining_km":        math.Round(remainingKm*100) / 100,
			"avg_speed_kmh":       math.Round(avgSpeedKmh*10) / 10,
			"eta_minutes":         etaMinutes,
			"estimated_arrival":   etaTimestamp.Format(time.RFC3339),
		},
	})
}

// SuggestAssignment recommends the best available driver + vehicle for a set of pending packages (Horizonte 2).
func (h *RoutingHandler) SuggestAssignment(ctx fiber.Ctx) error {
	tenantID, isGlobal := middleware.FilterTenantID(ctx)
	var req struct {
		PackageIDs []uint `json:"package_ids"`
	}
	_ = ctx.Bind().Body(&req)

	totalWeight := 0.0
	if len(req.PackageIDs) > 0 {
		for _, pid := range req.PackageIDs {
			var w sql.NullFloat64
			if err := h.db.QueryRow(`SELECT weight FROM packages WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)`, pid, isGlobal, tenantID).Scan(&w); err == nil && w.Valid {
				totalWeight += w.Float64
			}
		}
	}

	// Best available driver (active, no active order, fewest completed today for load balancing)
	var driverID uint
	var driverName, license string
	errD := h.db.QueryRowContext(ctx.Context(), `
		SELECT d.id, u.name || ' ' || u.lastname, d.license
		FROM drivers d
		JOIN users u ON u.id = d.iduser
		WHERE ($1::boolean = true OR d.tenant_id = $2) AND d.is_active = true
		  AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.iddriver = d.id AND o.status IN ('asignada', 'en camino'))
		ORDER BY (SELECT COUNT(*) FROM orders o WHERE o.iddriver = d.id AND o.create_at::date = CURRENT_DATE) ASC, d.id ASC
		LIMIT 1
	`, isGlobal, tenantID).Scan(&driverID, &driverName, &license)

	// Best available vehicle fitting totalWeight (tightest capacity >= totalWeight)
	var vehicleID uint
	var plate, vtype string
	var capKg float64
	errV := h.db.QueryRowContext(ctx.Context(), `
		SELECT v.id, v.plate, v.vehicletype, COALESCE(v.capacity_kg, 500)
		FROM vehicles v
		WHERE ($1::boolean = true OR v.tenant_id = $2) AND COALESCE(v.is_active, true) = true
		  AND COALESCE(v.capacity_kg, 500) >= $3
		  AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.idvehicle = v.id AND o.status IN ('asignada', 'en camino'))
		ORDER BY COALESCE(v.capacity_kg, 500) ASC, v.id ASC
		LIMIT 1
	`, isGlobal, tenantID, totalWeight).Scan(&vehicleID, &plate, &vtype, &capKg)

	resp := fiber.Map{
		"total_weight_kg": math.Round(totalWeight*100) / 100,
	}
	if errD == nil {
		resp["suggested_driver"] = fiber.Map{"id": driverID, "name": driverName, "license": license}
	}
	if errV == nil {
		resp["suggested_vehicle"] = fiber.Map{"id": vehicleID, "plate": plate, "vehicle_type": vtype, "capacity_kg": capKg}
	}
	return ctx.JSON(fiber.Map{"data": resp})
}

// ReverseGeocode translates GPS coordinates into a human-readable address via Nominatim OSM (Horizonte 2).
func (h *RoutingHandler) ReverseGeocode(ctx fiber.Ctx) error {
	latStr := ctx.Query("lat")
	lngStr := ctx.Query("lng")
	lat, err1 := strconv.ParseFloat(latStr, 64)
	lng, err2 := strconv.ParseFloat(lngStr, 64)
	if err1 != nil || err2 != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_coords", "message": "lat y lng numéricos son requeridos"})
	}

	endpoint := fmt.Sprintf("%s/reverse?format=jsonv2&lat=%.6f&lon=%.6f&accept-language=es", h.mapsCfg.NominatimURL, lat, lng)
	req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
	req.Header.Set("User-Agent", "ProTrack-Logistics/1.0")

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return ctx.JSON(fiber.Map{
			"data": fiber.Map{
				"display_name": fmt.Sprintf("%.5f, %.5f (Cartagena, Colombia)", lat, lng),
				"latitude":     lat,
				"longitude":    lng,
				"source":       "fallback",
			},
		})
	}
	defer resp.Body.Close()

	var payload struct {
		DisplayName string                 `json:"display_name"`
		Address     map[string]interface{} `json:"address"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.DisplayName == "" {
		payload.DisplayName = fmt.Sprintf("%.5f, %.5f", lat, lng)
	}

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"display_name": payload.DisplayName,
			"address":      payload.Address,
			"latitude":     lat,
			"longitude":    lng,
			"source":       "nominatim",
		},
	})
}

// ForwardGeocode resolves an address string to WGS84 coordinates via Nominatim OSM.
func (h *RoutingHandler) ForwardGeocode(ctx fiber.Ctx) error {
	q := strings.TrimSpace(ctx.Query("q"))
	if q == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "missing_query"})
	}

	endpoint := fmt.Sprintf("%s/search?format=jsonv2&limit=5&countrycodes=co&q=%s", h.mapsCfg.NominatimURL, url.QueryEscape(q))
	req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
	req.Header.Set("User-Agent", "ProTrack-Logistics/1.0")

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return ctx.JSON(fiber.Map{"data": []interface{}{}, "source": "unavailable"})
	}
	defer resp.Body.Close()

	var results []struct {
		DisplayName string `json:"display_name"`
		Lat         string `json:"lat"`
		Lon         string `json:"lon"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&results)

	out := make([]fiber.Map, 0, len(results))
	for _, r := range results {
		la, _ := strconv.ParseFloat(r.Lat, 64)
		lo, _ := strconv.ParseFloat(r.Lon, 64)
		out = append(out, fiber.Map{
			"display_name": r.DisplayName,
			"latitude":     la,
			"longitude":    lo,
		})
	}
	return ctx.JSON(fiber.Map{"data": out, "source": "nominatim"})
}

func optimizeNearestNeighbor2Opt(origin Waypoint, stops []Waypoint) []Waypoint {
	remaining := make([]Waypoint, len(stops))
	copy(remaining, stops)

	priorityScore := func(p string) float64 {
		switch strings.ToLower(p) {
		case "urgente":
			return 0.45
		case "alta":
			return 0.70
		default:
			return 1.0
		}
	}

	route := make([]Waypoint, 0, len(stops))
	curr := origin
	for len(remaining) > 0 {
		bestIdx := 0
		bestCost := math.MaxFloat64
		for i, cand := range remaining {
			cost := haversineKm(curr.Lat, curr.Lng, cand.Lat, cand.Lng) * priorityScore(cand.Priority)
			if cost < bestCost {
				bestCost = cost
				bestIdx = i
			}
		}
		curr = remaining[bestIdx]
		route = append(route, curr)
		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
	}

	// 2-opt local improvement for >= 4 stops (keeps high-priority order reasonably intact)
	if len(route) >= 4 {
		improved := true
		for iter := 0; improved && iter < 20; iter++ {
			improved = false
			for i := 0; i < len(route)-2; i++ {
				for k := i + 1; k < len(route)-1; k++ {
					a := origin
					if i > 0 {
						a = route[i-1]
					}
					b := route[i]
					c := route[k]
					d := route[k+1]
					before := haversineKm(a.Lat, a.Lng, b.Lat, b.Lng) + haversineKm(c.Lat, c.Lng, d.Lat, d.Lng)
					after := haversineKm(a.Lat, a.Lng, c.Lat, c.Lng) + haversineKm(b.Lat, b.Lng, d.Lat, d.Lng)
					if after+0.05 < before {
						for l, r := i, k; l < r; l, r = l+1, r-1 {
							route[l], route[r] = route[r], route[l]
						}
						improved = true
					}
				}
			}
		}
	}

	sort.SliceStable(route, func(i, j int) bool {
		return strings.EqualFold(route[i].Priority, "urgente") && !strings.EqualFold(route[j].Priority, "urgente")
	})
	return route
}

func (h *RoutingHandler) fetchOSRMRoute(origin Waypoint, ordered []Waypoint) (float64, int, [][2]float64) {
	if h.mapsCfg.OSRMURL == "" {
		return 0, 0, nil
	}
	coords := make([]string, 0, len(ordered)+1)
	coords = append(coords, fmt.Sprintf("%.6f,%.6f", origin.Lng, origin.Lat))
	for _, w := range ordered {
		coords = append(coords, fmt.Sprintf("%.6f,%.6f", w.Lng, w.Lat))
	}
	u := fmt.Sprintf("%s/route/v1/driving/%s?overview=full&geometries=geojson", h.mapsCfg.OSRMURL, strings.Join(coords, ";"))
	resp, err := h.httpClient.Get(u)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return 0, 0, nil
	}
	defer resp.Body.Close()

	var osrmResp struct {
		Routes []struct {
			Distance float64 `json:"distance"`
			Duration float64 `json:"duration"`
			Geometry struct {
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"routes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&osrmResp); err != nil || len(osrmResp.Routes) == 0 {
		return 0, 0, nil
	}

	r := osrmResp.Routes[0]
	poly := make([][2]float64, 0, len(r.Geometry.Coordinates))
	for _, c := range r.Geometry.Coordinates {
		if len(c) >= 2 {
			poly = append(poly, [2]float64{c[1], c[0]}) // [lat, lng]
		}
	}
	return r.Distance / 1000.0, int(math.Ceil(r.Duration / 60.0)), poly
}

func computeHaversineRoute(origin Waypoint, ordered []Waypoint) (float64, [][2]float64) {
	total := 0.0
	poly := make([][2]float64, 0, len(ordered)+1)
	poly = append(poly, [2]float64{origin.Lat, origin.Lng})
	prev := origin
	for _, w := range ordered {
		total += haversineKm(prev.Lat, prev.Lng, w.Lat, w.Lng) * 1.3
		poly = append(poly, [2]float64{w.Lat, w.Lng})
		prev = w
	}
	return total, poly
}

func haversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	const R = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180.0
	dLng := (lng2 - lng1) * math.Pi / 180.0
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180.0)*math.Cos(lat2*math.Pi/180.0)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

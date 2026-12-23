package routing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"protrack-backend/internal/middleware"

	"github.com/gofiber/fiber/v3"
)

type GeoCoord struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

type RouteStopPoint struct {
	ID          uint    `json:"id"`
	TypeStop    string  `json:"type_stop"`
	Description string  `json:"description"`
	Lat         float64 `json:"lat"`
	Lng         float64 `json:"lng"`
	Timestamp   string  `json:"timestamp"`
}

type OrderRouteGeometry struct {
	OrderID           uint             `json:"order_id"`
	Status            string           `json:"status"`
	Origin            *GeoCoord        `json:"origin,omitempty"`
	Destination       *GeoCoord        `json:"destination,omitempty"`
	SnappedPosition   *GeoCoord        `json:"snapped_position,omitempty"`
	Bearing           float64          `json:"bearing"`
	TraveledPath      [][2]float64     `json:"traveled_path"`
	RemainingPath     [][2]float64     `json:"remaining_path"`
	Stops             []RouteStopPoint `json:"stops,omitempty"`
	DistanceCoveredKm float64          `json:"distance_covered_km"`
	RemainingKm       float64          `json:"remaining_km"`
	ETAMinutes        int              `json:"eta_minutes"`
	AvgSpeedKmh       float64          `json:"avg_speed_kmh"`
	EstimatedArrival  string           `json:"estimated_arrival,omitempty"`
	RawPointsCount    int              `json:"raw_points_count"`
	Source            string           `json:"source"`
	RemainingSource   string           `json:"remaining_source"`
	ComputedAt        string           `json:"computed_at"`
}

type trackRawPoint struct {
	lat     float64
	lng     float64
	speed   float64
	heading float64
	ts      time.Time
}

type geometryCacheEntry struct {
	geom      *OrderRouteGeometry
	rawCount  int
	lastLat   float64
	lastLng   float64
	destLat   float64
	destLng   float64
	hasDest   bool
	status    string
	cachedAt  time.Time
	expiresAt time.Time
}

type routeGeometryCache struct {
	mu      sync.RWMutex
	entries map[uint]geometryCacheEntry
}

func newRouteGeometryCache() *routeGeometryCache {
	return &routeGeometryCache{
		entries: make(map[uint]geometryCacheEntry),
	}
}

const (
	osrmUserAgent            = "ProTrack-Logistics/1.0"
	geometryCacheMaxEntries  = 500
	geometryMinMoveKm        = 0.025 // 25 m
	geometryMinRecomputeGap  = 5 * time.Second
	geometryLiveTTL          = 25 * time.Second
	geometryFallbackTTL      = 12 * time.Second
	geometryFinalStatusTTL   = 5 * time.Minute
	maxTrackPointsForMatch   = 160
	osrmMatchChunkSize       = 75
	osrmMatchChunkOverlap    = 2
	osrmRouteChunkSize       = 22
	sparseGapThresholdKm     = 0.45
	dedupeMinDistanceKm      = 0.008 // 8 m
	maxSnapDisplacementKm    = 0.15  // 150 m
	defaultUrbanSpeedKmh     = 26.0
	fallbackUrbanTortuosity  = 1.25
)

func (c *routeGeometryCache) get(
	orderID uint,
	status string,
	rawCount int,
	lastPt *trackRawPoint,
	dest *GeoCoord,
	now time.Time,
) (*OrderRouteGeometry, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	entry, ok := c.entries[orderID]
	c.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) || entry.status != status {
		return nil, false
	}

	destChanged := (dest != nil) != entry.hasDest
	if !destChanged && dest != nil && haversineKm(dest.Lat, dest.Lng, entry.destLat, entry.destLng) > 0.02 {
		destChanged = true
	}
	if destChanged {
		return nil, false
	}

	// Keep public OSRM protected with a short minimum cooldown even when moving fast.
	if now.Sub(entry.cachedAt) < geometryMinRecomputeGap {
		return entry.geom, true
	}

	if entry.rawCount != rawCount {
		return nil, false
	}
	if lastPt != nil && haversineKm(lastPt.lat, lastPt.lng, entry.lastLat, entry.lastLng) >= geometryMinMoveKm {
		return nil, false
	}
	return entry.geom, true
}

func (c *routeGeometryCache) set(
	orderID uint,
	status string,
	rawCount int,
	lastPt *trackRawPoint,
	dest *GeoCoord,
	geom *OrderRouteGeometry,
	now time.Time,
) {
	if c == nil || geom == nil {
		return
	}
	ttl := geometryLiveTTL
	if isTerminalOrderStatus(status) {
		ttl = geometryFinalStatusTTL
	} else if geom.Source == "raw" || geom.RemainingSource == "haversine" {
		ttl = geometryFallbackTTL
	}

	entry := geometryCacheEntry{
		geom:      geom,
		rawCount:  rawCount,
		status:    status,
		cachedAt:  now,
		expiresAt: now.Add(ttl),
	}
	if lastPt != nil {
		entry.lastLat = lastPt.lat
		entry.lastLng = lastPt.lng
	}
	if dest != nil {
		entry.hasDest = true
		entry.destLat = dest.Lat
		entry.destLng = dest.Lng
	}

	c.mu.Lock()
	if len(c.entries) >= geometryCacheMaxEntries {
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= geometryCacheMaxEntries {
			var oldestKey uint
			var oldestTime time.Time
			first := true
			for k, v := range c.entries {
				if first || v.cachedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.cachedAt
					first = false
				}
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[orderID] = entry
	c.mu.Unlock()
}

func isTerminalOrderStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "entregado" || s == "cancelado"
}

// GetOrderGeometry returns OSRM map-matched traveled path + remaining street route for an order.
func (h *RoutingHandler) GetOrderGeometry(ctx fiber.Ctx) error {
	orderID, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || orderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	if h.db == nil {
		return ctx.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "db_unavailable"})
	}

	var (
		orderTenant uint
		orderDriver sql.NullInt64
		orderStatus string
	)
	if err := h.db.QueryRowContext(ctx.Context(),
		`SELECT tenant_id, iddriver, status FROM orders WHERE id = $1`, orderID,
	).Scan(&orderTenant, &orderDriver, &orderStatus); err != nil {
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

	geom, err := h.computeOrderGeometry(ctx.Context(), uint(orderID), orderStatus, true)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "geometry_error"})
	}
	return ctx.JSON(fiber.Map{"data": geom})
}

// GetPublicPackageGeometry returns privacy-safe snapped street geometry for public B2C tracking.
func (h *RoutingHandler) GetPublicPackageGeometry(ctx fiber.Ctx) error {
	numPackage := strings.TrimSpace(ctx.Params("num_package"))
	if numPackage == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "missing_parameter"})
	}
	if h.db == nil {
		return ctx.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "db_unavailable"})
	}

	var (
		orderID     sql.NullInt64
		pkgStatus   string
		orderStatus sql.NullString
		origLat     sql.NullFloat64
		origLng     sql.NullFloat64
		destLat     sql.NullFloat64
		destLng     sql.NullFloat64
	)
	err := h.db.QueryRowContext(ctx.Context(), `
		SELECT p.idorder, p.status, o.status,
		       a.origin_lat, a.origin_lng, a.destination_lat, a.destination_lng
		FROM packages p
		JOIN addresspackages a ON a.id = p.idaddresspackage
		LEFT JOIN orders o ON o.id = p.idorder
		WHERE p.numpackage = $1
		LIMIT 1
	`, numPackage).Scan(&orderID, &pkgStatus, &orderStatus, &origLat, &origLng, &destLat, &destLng)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "package_not_found"})
		}
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}

	var origin, dest *GeoCoord
	if origLat.Valid && origLng.Valid && isValidLatLng(origLat.Float64, origLng.Float64) {
		origin = &GeoCoord{Lat: origLat.Float64, Lng: origLng.Float64}
	}
	if destLat.Valid && destLng.Valid && isValidLatLng(destLat.Float64, destLng.Float64) {
		dest = &GeoCoord{Lat: destLat.Float64, Lng: destLng.Float64}
	}

	// Package without an order yet: return planned direct/OSRM street route between origin and destination.
	if !orderID.Valid || orderID.Int64 <= 0 {
		remaining := [][2]float64{}
		remKm := 0.0
		etaMin := 0
		remSource := "none"
		bearing := 0.0
		if origin != nil && dest != nil && !isTerminalOrderStatus(pkgStatus) {
			remaining, remKm, etaMin, remSource = h.computeRemainingPath(ctx.Context(), *origin, *dest)
			bearing = pathBearingFromStart(remaining)
		}
		return ctx.JSON(fiber.Map{
			"data": &OrderRouteGeometry{
				Status:          pkgStatus,
				Origin:          origin,
				Destination:     dest,
				Bearing:         roundDeg(bearing),
				TraveledPath:    [][2]float64{},
				RemainingPath:   remaining,
				RemainingKm:     round2(remKm),
				ETAMinutes:      etaMin,
				AvgSpeedKmh:     defaultUrbanSpeedKmh,
				Source:          "empty",
				RemainingSource: remSource,
				ComputedAt:      time.Now().UTC().Format(time.RFC3339),
			},
		})
	}

	status := pkgStatus
	if orderStatus.Valid && orderStatus.String != "" {
		status = orderStatus.String
	}
	geom, err := h.computeOrderGeometry(ctx.Context(), uint(orderID.Int64), status, false)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "geometry_error"})
	}

	// Ensure package-specific origin/dest fallback when order has no active remaining package match.
	if geom.Origin == nil && origin != nil {
		geom.Origin = origin
	}
	if geom.Destination == nil && dest != nil {
		geom.Destination = dest
	}
	if !includePublicStops {
		geomCopy := *geom
		geomCopy.Stops = nil
		return ctx.JSON(fiber.Map{"data": &geomCopy})
	}
	return ctx.JSON(fiber.Map{"data": geom})
}

const includePublicStops = false

func (h *RoutingHandler) computeOrderGeometry(
	ctx context.Context,
	orderID uint,
	status string,
	includeStops bool,
) (*OrderRouteGeometry, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT ST_Y(location::geometry), ST_X(location::geometry), recorded_at,
		       COALESCE(speed_kmh, 0), COALESCE(heading, 0)
		FROM (
			SELECT location, recorded_at, speed_kmh, heading, id
			FROM tracks
			WHERE idorder = $1
			ORDER BY recorded_at DESC, id DESC
			LIMIT 400
		) recent
		ORDER BY recorded_at ASC, id ASC
	`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rawPts []trackRawPoint
	for rows.Next() {
		var p trackRawPoint
		if rows.Scan(&p.lat, &p.lng, &p.ts, &p.speed, &p.heading) == nil && isValidLatLng(p.lat, p.lng) {
			rawPts = append(rawPts, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Fetch origin & next undelivered package destination (fallback to latest package if delivered).
	var origin, dest *GeoCoord
	var origLat, origLng, destLat, destLng sql.NullFloat64
	_ = h.db.QueryRowContext(ctx, `
		SELECT a.origin_lat, a.origin_lng, a.destination_lat, a.destination_lng
		FROM packages p
		JOIN addresspackages a ON a.id = p.idaddresspackage
		WHERE p.idorder = $1
		ORDER BY CASE WHEN p.status NOT IN ('entregado', 'cancelado') THEN 0 ELSE 1 END ASC, p.id ASC
		LIMIT 1
	`, orderID).Scan(&origLat, &origLng, &destLat, &destLng)
	if origLat.Valid && origLng.Valid && isValidLatLng(origLat.Float64, origLng.Float64) {
		origin = &GeoCoord{Lat: origLat.Float64, Lng: origLng.Float64}
	}
	if destLat.Valid && destLng.Valid && isValidLatLng(destLat.Float64, destLng.Float64) {
		dest = &GeoCoord{Lat: destLat.Float64, Lng: destLng.Float64}
	}

	var lastRawPtr *trackRawPoint
	if len(rawPts) > 0 {
		last := rawPts[len(rawPts)-1]
		lastRawPtr = &last
	}

	now := time.Now().UTC()
	if cached, ok := h.geomCache.get(orderID, status, len(rawPts), lastRawPtr, dest, now); ok {
		if includeStops {
			copied := *cached
			copied.Stops = h.loadOrderStops(ctx, orderID)
			return &copied, nil
		}
		return cached, nil
	}

	cleanPts := dedupeAndLimitPoints(rawPts, maxTrackPointsForMatch)
	traveled, coveredKm, traveledSource := h.buildTraveledPath(ctx, cleanPts)

	// Origin falls back to first recorded point if package address didn't store origin_lat/lng.
	if origin == nil && len(traveled) > 0 {
		origin = &GeoCoord{Lat: traveled[0][0], Lng: traveled[0][1]}
	}

	avgSpeedKmh := estimateAvgSpeedKmh(rawPts, coveredKm)

	remaining := [][2]float64{}
	remainingKm := 0.0
	etaMinutes := 0
	remainingSource := "none"

	var currentRef *GeoCoord
	if len(rawPts) > 0 {
		last := rawPts[len(rawPts)-1]
		currentRef = snapPositionToRoad(traveled, nil, last)
	} else if origin != nil {
		currentRef = origin
	}

	if !isTerminalOrderStatus(status) && currentRef != nil && dest != nil {
		remaining, remainingKm, etaMinutes, remainingSource = h.computeRemainingPath(ctx, *currentRef, *dest)
		// Refine snap position against remaining path if traveled path was empty/coarse.
		if len(rawPts) > 0 {
			currentRef = snapPositionToRoad(traveled, remaining, rawPts[len(rawPts)-1])
		}
		if remainingSource == "haversine" && avgSpeedKmh > 0 {
			etaMinutes = int(math.Ceil((remainingKm / avgSpeedKmh) * 60.0))
		}
	}

	bearing := resolveVehicleBearing(rawPts, traveled, remaining)
	if traveled == nil {
		traveled = [][2]float64{}
	}
	if remaining == nil {
		remaining = [][2]float64{}
	}

	estArrival := ""
	if etaMinutes > 0 && !isTerminalOrderStatus(status) {
		estArrival = now.Add(time.Duration(etaMinutes) * time.Minute).Format(time.RFC3339)
	}

	geom := &OrderRouteGeometry{
		OrderID:           orderID,
		Status:            status,
		Origin:            origin,
		Destination:       dest,
		SnappedPosition:   currentRef,
		Bearing:           roundDeg(bearing),
		TraveledPath:      traveled,
		RemainingPath:     remaining,
		DistanceCoveredKm: round2(coveredKm),
		RemainingKm:       round2(remainingKm),
		ETAMinutes:        etaMinutes,
		AvgSpeedKmh:       math.Round(avgSpeedKmh*10) / 10,
		EstimatedArrival:  estArrival,
		RawPointsCount:    len(rawPts),
		Source:            traveledSource,
		RemainingSource:   remainingSource,
		ComputedAt:        now.Format(time.RFC3339),
	}

	h.geomCache.set(orderID, status, len(rawPts), lastRawPtr, dest, geom, now)

	if includeStops {
		copied := *geom
		copied.Stops = h.loadOrderStops(ctx, orderID)
		return &copied, nil
	}
	return geom, nil
}

func (h *RoutingHandler) loadOrderStops(ctx context.Context, orderID uint) []RouteStopPoint {
	rows, err := h.db.QueryContext(ctx, `
		SELECT id, typestop, COALESCE(description, ''), timestamp,
		       ST_Y(stoplocation::geometry), ST_X(stoplocation::geometry)
		FROM deliverystops
		WHERE idorder = $1
		ORDER BY timestamp ASC
	`, orderID)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var stops []RouteStopPoint
	for rows.Next() {
		var s RouteStopPoint
		var ts time.Time
		if rows.Scan(&s.ID, &s.TypeStop, &s.Description, &ts, &s.Lat, &s.Lng) == nil && isValidLatLng(s.Lat, s.Lng) {
			s.Timestamp = ts.Format(time.RFC3339)
			stops = append(stops, s)
		}
	}
	return stops
}

func (h *RoutingHandler) buildTraveledPath(ctx context.Context, pts []trackRawPoint) ([][2]float64, float64, string) {
	if len(pts) == 0 {
		return [][2]float64{}, 0, "empty"
	}
	if len(pts) == 1 {
		return [][2]float64{{pts[0].lat, pts[0].lng}}, 0, "raw"
	}

	// Sparse GPS points (e.g. tunnel recovery or seed coordinates spaced > 450 m apart)
	// snap much more realistically along roads with OSRM /route than with /match.
	if hasSparseGaps(pts) {
		if poly, distKm, ok := h.fetchOSRMRouteChunked(ctx, pts); ok && len(poly) >= 2 {
			return poly, distKm, "osrm_route"
		}
		raw := rawPointsToCoords(pts)
		return raw, computePathDistanceKm(raw), "raw"
	}

	// Dense GPS trace: snap directly to streets via OSRM /match.
	if poly, distKm, partial, ok := h.fetchOSRMMatchChunked(ctx, pts); ok && len(poly) >= 2 {
		src := "osrm_match"
		if partial {
			src = "hybrid"
		}
		return poly, distKm, src
	}

	// Fallback: subsample and connect via OSRM /route so the line still follows real streets.
	subsampled := dedupeAndLimitPoints(pts, 20)
	if poly, distKm, ok := h.fetchOSRMRouteChunked(ctx, subsampled); ok && len(poly) >= 2 {
		return poly, distKm, "osrm_route"
	}

	raw := rawPointsToCoords(pts)
	return raw, computePathDistanceKm(raw), "raw"
}

func (h *RoutingHandler) fetchOSRMMatchChunked(ctx context.Context, pts []trackRawPoint) ([][2]float64, float64, bool, bool) {
	if h.mapsCfg.OSRMURL == "" || len(pts) < 2 {
		return nil, 0, false, false
	}

	var combined [][2]float64
	totalDist := 0.0
	usedFallback := false
	chunkCount := 0
	step := osrmMatchChunkSize - osrmMatchChunkOverlap

	for start := 0; start < len(pts); start += step {
		end := start + osrmMatchChunkSize
		if end > len(pts) {
			end = len(pts)
		}
		chunk := pts[start:end]
		if len(chunk) < 2 {
			break
		}
		chunkCount++

		poly, distKm, partial, ok := h.fetchOSRMMatch(ctx, chunk, 35, true)
		if !ok {
			poly, distKm, partial, ok = h.fetchOSRMMatch(ctx, chunk, 55, false)
		}
		if !ok || len(poly) < 2 {
			// Bridge this chunk via OSRM /route before giving up on the chunk.
			if rPoly, rDist, rOk := h.fetchOSRMRouteChunked(ctx, dedupeAndLimitPoints(chunk, 12)); rOk && len(rPoly) >= 2 {
				poly, distKm = rPoly, rDist
				usedFallback = true
			} else {
				return nil, 0, false, false
			}
		} else if partial {
			usedFallback = true
		}

		combined = appendPathWithoutDuplicateJoin(combined, poly)
		totalDist += distKm

		if end == len(pts) {
			break
		}
	}

	if len(combined) < 2 {
		return nil, 0, false, false
	}
	// Recompute distance over combined polyline only when chunks overlapped.
	if chunkCount > 1 {
		if recomputed := computePathDistanceKm(combined); recomputed > 0 {
			totalDist = recomputed
		}
	}
	return combined, totalDist, usedFallback, true
}

func (h *RoutingHandler) fetchOSRMMatch(
	ctx context.Context,
	pts []trackRawPoint,
	radiusMeters int,
	includeTimestamps bool,
) ([][2]float64, float64, bool, bool) {
	coords := make([]string, len(pts))
	radiuses := make([]string, len(pts))
	timestamps := make([]string, len(pts))
	tsStrictlyIncreasing := includeTimestamps

	var prevSec int64
	for i, p := range pts {
		coords[i] = fmt.Sprintf("%.6f,%.6f", p.lng, p.lat)
		radiuses[i] = strconv.Itoa(radiusMeters)
		sec := p.ts.Unix()
		if i > 0 && sec <= prevSec {
			tsStrictlyIncreasing = false
		}
		prevSec = sec
		timestamps[i] = strconv.FormatInt(sec, 10)
	}

	u := fmt.Sprintf(
		"%s/match/v1/driving/%s?overview=full&geometries=geojson&tidy=true&gaps=ignore&radiuses=%s",
		h.mapsCfg.OSRMURL,
		strings.Join(coords, ";"),
		strings.Join(radiuses, ";"),
	)
	if tsStrictlyIncreasing && len(pts) >= 2 {
		u += "&timestamps=" + strings.Join(timestamps, ";")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, false, false
	}
	req.Header.Set("User-Agent", osrmUserAgent)

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, 0, false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, false, false
	}

	var osrmResp struct {
		Code      string `json:"code"`
		Matchings []struct {
			Distance float64 `json:"distance"`
			Geometry struct {
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"matchings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&osrmResp); err != nil {
		return nil, 0, false, false
	}
	if osrmResp.Code != "Ok" || len(osrmResp.Matchings) == 0 {
		return nil, 0, false, false
	}

	var combined [][2]float64
	distMeters := 0.0
	partial := len(osrmResp.Matchings) > 1
	for _, m := range osrmResp.Matchings {
		seg := make([][2]float64, 0, len(m.Geometry.Coordinates))
		for _, c := range m.Geometry.Coordinates {
			if len(c) >= 2 {
				seg = append(seg, [2]float64{c[1], c[0]})
			}
		}
		if len(seg) == 0 {
			continue
		}
		if len(combined) > 0 {
			prev := combined[len(combined)-1]
			next := seg[0]
			if haversineKm(prev[0], prev[1], next[0], next[1]) > 0.12 {
				if bridge, _, _, ok := h.fetchOSRMLeg(ctx, GeoCoord{prev[0], prev[1]}, GeoCoord{next[0], next[1]}); ok && len(bridge) >= 2 {
					combined = appendPathWithoutDuplicateJoin(combined, bridge)
				}
			}
		}
		combined = appendPathWithoutDuplicateJoin(combined, seg)
		distMeters += m.Distance
	}

	if len(combined) < 2 {
		return nil, 0, false, false
	}
	return combined, distMeters / 1000.0, partial, true
}

func (h *RoutingHandler) fetchOSRMRouteChunked(ctx context.Context, pts []trackRawPoint) ([][2]float64, float64, bool) {
	if h.mapsCfg.OSRMURL == "" || len(pts) < 2 {
		return nil, 0, false
	}

	var combined [][2]float64
	totalKm := 0.0
	step := osrmRouteChunkSize - 1

	for start := 0; start < len(pts); start += step {
		end := start + osrmRouteChunkSize
		if end > len(pts) {
			end = len(pts)
		}
		chunk := pts[start:end]
		if len(chunk) < 2 {
			break
		}

		coords := make([]string, len(chunk))
		for i, p := range chunk {
			coords[i] = fmt.Sprintf("%.6f,%.6f", p.lng, p.lat)
		}
		u := fmt.Sprintf(
			"%s/route/v1/driving/%s?overview=full&geometries=geojson&steps=false",
			h.mapsCfg.OSRMURL,
			strings.Join(coords, ";"),
		)

		poly, distKm, _, ok := h.executeOSRMRouteURL(ctx, u)
		if !ok || len(poly) < 2 {
			return nil, 0, false
		}
		combined = appendPathWithoutDuplicateJoin(combined, poly)
		totalKm += distKm

		if end == len(pts) {
			break
		}
	}

	if len(combined) < 2 {
		return nil, 0, false
	}
	return combined, totalKm, true
}

func (h *RoutingHandler) computeRemainingPath(
	ctx context.Context,
	curr GeoCoord,
	dest GeoCoord,
) ([][2]float64, float64, int, string) {
	straightKm := haversineKm(curr.Lat, curr.Lng, dest.Lat, dest.Lng)
	if straightKm < 0.03 {
		return [][2]float64{{curr.Lat, curr.Lng}, {dest.Lat, dest.Lng}}, 0, 0, "arrived"
	}

	if poly, distKm, durMin, ok := h.fetchOSRMLeg(ctx, curr, dest); ok && len(poly) >= 2 {
		return poly, distKm, durMin, "osrm_route"
	}

	fallbackKm := straightKm * fallbackUrbanTortuosity
	fallbackMin := int(math.Ceil((fallbackKm / defaultUrbanSpeedKmh) * 60.0))
	return [][2]float64{{curr.Lat, curr.Lng}, {dest.Lat, dest.Lng}}, fallbackKm, fallbackMin, "haversine"
}

func (h *RoutingHandler) fetchOSRMLeg(
	ctx context.Context,
	from GeoCoord,
	to GeoCoord,
) ([][2]float64, float64, int, bool) {
	if h.mapsCfg.OSRMURL == "" {
		return nil, 0, 0, false
	}
	u := fmt.Sprintf(
		"%s/route/v1/driving/%.6f,%.6f;%.6f,%.6f?overview=full&geometries=geojson&steps=false",
		h.mapsCfg.OSRMURL, from.Lng, from.Lat, to.Lng, to.Lat,
	)
	return h.executeOSRMRouteURL(ctx, u)
}

func (h *RoutingHandler) executeOSRMRouteURL(ctx context.Context, u string) ([][2]float64, float64, int, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, 0, false
	}
	req.Header.Set("User-Agent", osrmUserAgent)

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, 0, false
	}

	var osrmResp struct {
		Code   string `json:"code"`
		Routes []struct {
			Distance float64 `json:"distance"`
			Duration float64 `json:"duration"`
			Geometry struct {
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"routes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&osrmResp); err != nil {
		return nil, 0, 0, false
	}
	if len(osrmResp.Routes) == 0 {
		return nil, 0, 0, false
	}
	r := osrmResp.Routes[0]
	poly := make([][2]float64, 0, len(r.Geometry.Coordinates))
	for _, c := range r.Geometry.Coordinates {
		if len(c) >= 2 {
			poly = append(poly, [2]float64{c[1], c[0]}) // [lat, lng]
		}
	}
	if len(poly) < 2 {
		return nil, 0, 0, false
	}
	return poly, r.Distance / 1000.0, int(math.Ceil(r.Duration / 60.0)), true
}

func dedupeAndLimitPoints(pts []trackRawPoint, maxPoints int) []trackRawPoint {
	if len(pts) <= 1 {
		return pts
	}
	deduped := make([]trackRawPoint, 0, len(pts))
	deduped = append(deduped, pts[0])
	for i := 1; i < len(pts)-1; i++ {
		prev := deduped[len(deduped)-1]
		if haversineKm(prev.lat, prev.lng, pts[i].lat, pts[i].lng) >= dedupeMinDistanceKm {
			deduped = append(deduped, pts[i])
		}
	}
	// Always keep the most recent GPS position.
	last := pts[len(pts)-1]
	if haversineKm(deduped[len(deduped)-1].lat, deduped[len(deduped)-1].lng, last.lat, last.lng) >= 0.001 || len(deduped) == 1 {
		deduped = append(deduped, last)
	} else {
		deduped[len(deduped)-1] = last
	}

	if maxPoints <= 2 || len(deduped) <= maxPoints {
		return deduped
	}
	sampled := make([]trackRawPoint, 0, maxPoints)
	sampled = append(sampled, deduped[0])
	step := float64(len(deduped)-1) / float64(maxPoints-1)
	for i := 1; i < maxPoints-1; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx <= 0 {
			idx = 1
		}
		if idx >= len(deduped)-1 {
			idx = len(deduped) - 2
		}
		sampled = append(sampled, deduped[idx])
	}
	sampled = append(sampled, deduped[len(deduped)-1])
	return sampled
}

func hasSparseGaps(pts []trackRawPoint) bool {
	if len(pts) < 2 {
		return false
	}
	largeGaps := 0
	for i := 1; i < len(pts); i++ {
		if haversineKm(pts[i-1].lat, pts[i-1].lng, pts[i].lat, pts[i].lng) > sparseGapThresholdKm {
			largeGaps++
		}
	}
	if len(pts) <= 4 && largeGaps > 0 {
		return true
	}
	return float64(largeGaps)/float64(len(pts)-1) >= 0.5
}

func snapPositionToRoad(traveled, remaining [][2]float64, raw trackRawPoint) *GeoCoord {
	if len(traveled) > 0 {
		last := traveled[len(traveled)-1]
		if haversineKm(last[0], last[1], raw.lat, raw.lng) <= maxSnapDisplacementKm {
			return &GeoCoord{Lat: last[0], Lng: last[1]}
		}
	}
	if len(remaining) > 0 {
		first := remaining[0]
		if haversineKm(first[0], first[1], raw.lat, raw.lng) <= maxSnapDisplacementKm {
			return &GeoCoord{Lat: first[0], Lng: first[1]}
		}
	}
	return &GeoCoord{Lat: raw.lat, Lng: raw.lng}
}

func resolveVehicleBearing(rawPts []trackRawPoint, traveled, remaining [][2]float64) float64 {
	// Prefer road-aligned bearing from the snapped remaining route start (looks forward down the street).
	if b, ok := pathBearingFromEnd(traveled); ok {
		return b
	}
	if len(rawPts) > 0 {
		last := rawPts[len(rawPts)-1]
		if last.speed > 3 && last.heading > 0 && last.heading <= 360 {
			return last.heading
		}
	}
	if b := pathBearingFromStart(remaining); b != 0 {
		return b
	}
	return 0
}

func pathBearingFromEnd(path [][2]float64) (float64, bool) {
	if len(path) < 2 {
		return 0, false
	}
	last := path[len(path)-1]
	for i := len(path) - 2; i >= 0; i-- {
		if haversineKm(path[i][0], path[i][1], last[0], last[1]) >= 0.005 {
			return computeBearingDeg(path[i][0], path[i][1], last[0], last[1]), true
		}
	}
	return 0, false
}

func pathBearingFromStart(path [][2]float64) float64 {
	if len(path) < 2 {
		return 0
	}
	first := path[0]
	for i := 1; i < len(path); i++ {
		if haversineKm(first[0], first[1], path[i][0], path[i][1]) >= 0.005 {
			return computeBearingDeg(first[0], first[1], path[i][0], path[i][1])
		}
	}
	return 0
}

func computeBearingDeg(lat1, lng1, lat2, lng2 float64) float64 {
	phi1 := lat1 * math.Pi / 180.0
	phi2 := lat2 * math.Pi / 180.0
	dLng := (lng2 - lng1) * math.Pi / 180.0
	y := math.Sin(dLng) * math.Cos(phi2)
	x := math.Cos(phi1)*math.Sin(phi2) - math.Sin(phi1)*math.Cos(phi2)*math.Cos(dLng)
	deg := math.Atan2(y, x) * 180.0 / math.Pi
	return math.Mod(deg+360.0, 360.0)
}

func rawPointsToCoords(pts []trackRawPoint) [][2]float64 {
	out := make([][2]float64, len(pts))
	for i, p := range pts {
		out[i] = [2]float64{p.lat, p.lng}
	}
	return out
}

func computePathDistanceKm(path [][2]float64) float64 {
	total := 0.0
	for i := 1; i < len(path); i++ {
		total += haversineKm(path[i-1][0], path[i-1][1], path[i][0], path[i][1])
	}
	return total
}

func appendPathWithoutDuplicateJoin(dst, seg [][2]float64) [][2]float64 {
	if len(seg) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return append(dst, seg...)
	}
	last := dst[len(dst)-1]
	startIdx := 0
	for startIdx < len(seg) && haversineKm(last[0], last[1], seg[startIdx][0], seg[startIdx][1]) < 0.002 {
		startIdx++
	}
	return append(dst, seg[startIdx:]...)
}

func estimateAvgSpeedKmh(rawPts []trackRawPoint, coveredKm float64) float64 {
	avg := defaultUrbanSpeedKmh
	if len(rawPts) >= 2 {
		elapsedHrs := rawPts[len(rawPts)-1].ts.Sub(rawPts[0].ts).Hours()
		if elapsedHrs > 0.01 && coveredKm > 0.05 {
			calc := coveredKm / elapsedHrs
			if calc >= 5 && calc <= 110 {
				avg = calc
			}
		}
	}
	return avg
}

func isValidLatLng(lat, lng float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lng) &&
		lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180 &&
		(lat != 0 || lng != 0)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func roundDeg(v float64) float64 {
	return math.Round(v*10) / 10
}

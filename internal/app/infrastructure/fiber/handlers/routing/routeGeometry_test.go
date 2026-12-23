package routing

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"protrack-backend/internal/app/infrastructure/config"
)

func TestDedupeAndLimitPoints(t *testing.T) {
	base := time.Now().UTC()
	pts := []trackRawPoint{
		{lat: 10.3910, lng: -75.4794, ts: base},
		{lat: 10.39102, lng: -75.47941, ts: base.Add(2 * time.Second)}, // ~2m noise -> dropped
		{lat: 10.3920, lng: -75.4794, ts: base.Add(15 * time.Second)},
		{lat: 10.3930, lng: -75.4794, ts: base.Add(30 * time.Second)},
		{lat: 10.3940, lng: -75.4794, ts: base.Add(45 * time.Second)},
	}

	out := dedupeAndLimitPoints(pts, 10)
	if len(out) != 4 {
		t.Fatalf("expected 4 deduplicated points, got %d", len(out))
	}
	if out[0].lat != pts[0].lat || out[len(out)-1].lat != pts[len(pts)-1].lat {
		t.Fatalf("expected first and last points preserved")
	}

	limited := dedupeAndLimitPoints(pts, 3)
	if len(limited) != 3 {
		t.Fatalf("expected 3 sampled points, got %d", len(limited))
	}
	if limited[0].lat != pts[0].lat || limited[2].lat != pts[len(pts)-1].lat {
		t.Fatalf("expected endpoints preserved when limiting")
	}
}

func TestHasSparseGaps(t *testing.T) {
	base := time.Now().UTC()
	dense := []trackRawPoint{
		{lat: 10.3910, lng: -75.4794, ts: base},
		{lat: 10.3915, lng: -75.4794, ts: base.Add(10 * time.Second)},
		{lat: 10.3920, lng: -75.4794, ts: base.Add(20 * time.Second)},
	}
	if hasSparseGaps(dense) {
		t.Fatalf("expected dense trace not to be flagged as sparse")
	}

	sparse := []trackRawPoint{
		{lat: 10.3525, lng: -75.5021, ts: base},
		{lat: 10.3820, lng: -75.5240, ts: base.Add(20 * time.Minute)},
		{lat: 10.3980, lng: -75.5410, ts: base.Add(40 * time.Minute)},
	}
	if !hasSparseGaps(sparse) {
		t.Fatalf("expected seed-style wide gaps to be flagged as sparse")
	}
}

func TestComputeBearingDeg(t *testing.T) {
	cases := []struct {
		name               string
		lat1, lng1         float64
		lat2, lng2         float64
		wantMin, wantMax   float64
	}{
		{"north", 10.0, -75.0, 10.01, -75.0, -1, 1},
		{"east", 10.0, -75.0, 10.0, -74.99, 89, 91},
		{"south", 10.01, -75.0, 10.0, -75.0, 179, 181},
		{"west", 10.0, -74.99, 10.0, -75.0, 269, 271},
	}
	for _, tc := range cases {
		got := computeBearingDeg(tc.lat1, tc.lng1, tc.lat2, tc.lng2)
		if tc.name == "north" {
			if !(got <= 1 || got >= 359) {
				t.Fatalf("%s bearing = %f, want ~0", tc.name, got)
			}
			continue
		}
		if got < tc.wantMin || got > tc.wantMax {
			t.Fatalf("%s bearing = %f, want [%f, %f]", tc.name, got, tc.wantMin, tc.wantMax)
		}
	}
}

func TestBuildTraveledPathUsesOSRMMatchForDenseAndRouteForSparse(t *testing.T) {
	var hitMatch, hitRoute int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/match/v1/driving/"):
			hitMatch++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": "Ok",
				"matchings": []map[string]any{
					{
						"distance": 420.0,
						"geometry": map[string]any{
							"coordinates": [][]float64{
								{-75.5400, 10.3980},
								{-75.5405, 10.3985},
								{-75.5410, 10.3990},
								{-75.5415, 10.3996},
							},
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/route/v1/driving/"):
			hitRoute++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": "Ok",
				"routes": []map[string]any{
					{
						"distance": 6500.0,
						"duration": 900.0,
						"geometry": map[string]any{
							"coordinates": [][]float64{
								{-75.5021, 10.3525},
								{-75.5150, 10.3690},
								{-75.5240, 10.3820},
								{-75.5410, 10.3980},
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	h := NewRoutingHandler(nil, config.MapsConfig{OSRMURL: srv.URL})
	base := time.Now().UTC().Add(-10 * time.Minute)

	// Dense trace -> /match
	dense := []trackRawPoint{
		{lat: 10.3980, lng: -75.5400, ts: base},
		{lat: 10.3985, lng: -75.5405, ts: base.Add(15 * time.Second)},
		{lat: 10.3990, lng: -75.5410, ts: base.Add(30 * time.Second)},
		{lat: 10.3996, lng: -75.5415, ts: base.Add(45 * time.Second)},
	}
	path, dist, src := h.buildTraveledPath(context.Background(), dense)
	if src != "osrm_match" || len(path) != 4 || math.Abs(dist-0.42) > 0.05 || hitMatch == 0 {
		t.Fatalf("dense match unexpected: src=%s len=%d dist=%f hitMatch=%d", src, len(path), dist, hitMatch)
	}

	// Sparse trace -> /route
	sparse := []trackRawPoint{
		{lat: 10.3525, lng: -75.5021, ts: base},
		{lat: 10.3820, lng: -75.5240, ts: base.Add(15 * time.Minute)},
		{lat: 10.3980, lng: -75.5410, ts: base.Add(30 * time.Minute)},
	}
	rPath, rDist, rSrc := h.buildTraveledPath(context.Background(), sparse)
	if rSrc != "osrm_route" || len(rPath) != 4 || math.Abs(rDist-6.5) > 0.01 || hitRoute == 0 {
		t.Fatalf("sparse route unexpected: src=%s len=%d dist=%f hitRoute=%d", rSrc, len(rPath), rDist, hitRoute)
	}

	// Remaining path -> /route
	remPath, remKm, etaMin, remSrc := h.computeRemainingPath(context.Background(), GeoCoord{10.3980, -75.5410}, GeoCoord{10.4027, -75.5542})
	if remSrc != "osrm_route" || len(remPath) < 2 || remKm <= 0 || etaMin != 15 {
		t.Fatalf("remaining route unexpected: src=%s len=%d km=%f eta=%d", remSrc, len(remPath), remKm, etaMin)
	}
}

func TestRouteGeometryCacheInvalidation(t *testing.T) {
	c := newRouteGeometryCache()
	now := time.Now().UTC()
	p1 := &trackRawPoint{lat: 10.3910, lng: -75.4794, ts: now}
	dest := &GeoCoord{Lat: 10.4027, Lng: -75.5542}
	g := &OrderRouteGeometry{OrderID: 1, Source: "osrm_match", RemainingSource: "osrm_route"}

	c.set(1, "en camino", 10, p1, dest, g, now)

	// Immediate hit within cooldown even if moved
	pMoved := &trackRawPoint{lat: 10.3950, lng: -75.4820, ts: now.Add(time.Second)}
	if _, ok := c.get(1, "en camino", 11, pMoved, dest, now.Add(2*time.Second)); !ok {
		t.Fatalf("expected cache hit within min recompute cooldown")
	}

	// Still cached after cooldown if same count and small jitter (< 25m)
	pJitter := &trackRawPoint{lat: 10.39105, lng: -75.47945, ts: now.Add(8 * time.Second)}
	if _, ok := c.get(1, "en camino", 10, pJitter, dest, now.Add(8*time.Second)); !ok {
		t.Fatalf("expected cache hit for small GPS jitter")
	}

	// Invalidated after cooldown when moved > 25m
	if _, ok := c.get(1, "en camino", 10, pMoved, dest, now.Add(8*time.Second)); ok {
		t.Fatalf("expected cache miss when moved >= 25m after cooldown")
	}

	// Invalidated immediately if destination changes
	otherDest := &GeoCoord{Lat: 10.4258, Lng: -75.5498}
	if _, ok := c.get(1, "en camino", 10, p1, otherDest, now.Add(time.Second)); ok {
		t.Fatalf("expected cache miss when destination changes")
	}
}

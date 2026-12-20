package routing

import "testing"

func TestOptimizeNearestNeighbor2Opt(t *testing.T) {
	origin := Waypoint{Label: "Mamonal", Lat: 10.3525, Lng: -75.5021}
	stops := []Waypoint{
		{ID: 1, Label: "Bocagrande", Lat: 10.4027, Lng: -75.5542, Priority: "normal"},
		{ID: 2, Label: "Manga", Lat: 10.4106, Lng: -75.5370, Priority: "urgente"},
		{ID: 3, Label: "Centro", Lat: 10.4258, Lng: -75.5498, Priority: "normal"},
		{ID: 4, Label: "Pie de la Popa", Lat: 10.4220, Lng: -75.5320, Priority: "alta"},
	}

	ordered := optimizeNearestNeighbor2Opt(origin, stops)
	if len(ordered) != 4 {
		t.Fatalf("expected 4 waypoints, got %d", len(ordered))
	}
	if ordered[0].ID != 2 {
		t.Fatalf("expected urgente waypoint #2 first, got #%d", ordered[0].ID)
	}
	dist, poly := computeHaversineRoute(origin, ordered)
	if dist <= 0 || len(poly) != 5 {
		t.Fatalf("expected positive distance and 5 polyline points, got dist=%f pts=%d", dist, len(poly))
	}
}

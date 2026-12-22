package routers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"net/http/httptest"
	"os"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/middleware"
	"testing"
	"time"
)

func TestPointRules(t *testing.T) {
	now := time.Now()
	lat, lng, accuracy := 4.7, -74.2, 12.
	p := gpsPoint{ID: uuid.New(), Lat: &lat, Lng: &lng, Accuracy: &accuracy, Timestamp: now.UnixMilli()}
	if !p.valid(now, now) {
		t.Fatal("valid GPS rejected")
	}
	for _, change := range []func(*gpsPoint){
		func(p *gpsPoint) { p.Lat = nil }, func(p *gpsPoint) { p.Simulated = true }, func(p *gpsPoint) { p.Timestamp = now.Add(time.Hour).UnixMilli() }, func(p *gpsPoint) { p.Speed = -1 }, func(p *gpsPoint) { p.ID = uuid.Nil },
	} {
		bad := p
		change(&bad)
		if bad.valid(now, now) {
			t.Fatal("accepted invalid point")
		}
	}
}

// Use only a disposable migrated database with the development seed.
func TestNativeSession(t *testing.T) {
	dsn := os.Getenv("GPS_TEST_DSN")
	if dsn == "" {
		t.Skip("GPS_TEST_DSN not set")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hub := ws.NewHub(nil, nil, db)
	hub.Connect(t.Context())
	g := gpsAPI{db, hub}
	app := fiber.New()
	jwt := auth.NewJWTService(uuid.NewString())
	SetAuthRouter(app, db, jwt, hub)
	app.Post("/positions", g.positions)
	app.Use(middleware.JWTAuthWithDB(jwt, db))
	app.Post("/sessions", g.session)
	app.Post("/sessions/history", g.history)
	app.Post("/sessions/:id/renew", g.session)
	app.Delete("/sessions/:id", g.close)

	send := func(method, url, token string, body any, want int) map[string]any {
		t.Helper()
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(method, url, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: %d expected %d", url, res.StatusCode, want)
		}
		var out map[string]any
		json.NewDecoder(res.Body).Decode(&out)
		return out
	}
	login := send("POST", "/auth/login", "", fiber.Map{"email": "carlos.martinez@protrack.co", "password": "Password123!"}, 200)
	rt := fiber.Map{"refresh_token": login["refresh_token"]}
	next := send("POST", "/auth/refresh", "", rt, 200)
	send("POST", "/auth/refresh", "", rt, 401)
	access := next["token"].(string)
	send("POST", "/sessions", access, fiber.Map{"order_id": 2}, 403)
	session := send("POST", "/sessions", access, fiber.Map{"order_id": 1}, 200)
	sid := session["session_id"].(string)
	token := session["tracking_token"].(string)
	makePoint := func(n int) fiber.Map {
		return fiber.Map{"id": uuid.NewString(), "lat": 5 + n, "lng": -74, "timestamp": time.Now().Add(-time.Duration(n) * time.Second).UnixMilli(), "accuracy": 10, "speed": 3, "heading": 2}
	}
	pulse := fiber.Map{"sessionId": sid, "heartbeat": true}
	send("POST", "/positions", token, pulse, 200)
	var seen bool
	if err := db.QueryRow("SELECT last_seen_at IS NOT NULL FROM tracking_sessions WHERE id=$1", sid).Scan(&seen); err != nil || !seen {
		t.Fatal("missing heartbeat", err)
	}
	bad := makePoint(0)
	bad["lat"] = 102
	rejected := send("POST", "/positions", token, fiber.Map{"sessionId": sid, "positions": []fiber.Map{bad}}, 200)
	if len(rejected["rejected"].([]any)) != 1 {
		t.Fatal("invalid GPS was not classified")
	}
	points := []fiber.Map{makePoint(0), makePoint(1)}
	body := fiber.Map{"sessionId": sid, "positions": points}
	send("POST", "/positions", "wrong", body, 401)
	if send("POST", "/positions", token, body, 200)["saved"] != float64(2) {
		t.Fatal("missing points")
	}
	if send("POST", "/positions", token, body, 200)["duplicates"] != float64(2) {
		t.Fatal("duplicate")
	}
	points[0] = makePoint(2)
	send("POST", "/positions", token, body, 200)
	latest, err := hub.Locations(t.Context(), map[uint]uint{1: 1})
	if err != nil || latest[1].Lat != 5 {
		t.Fatal(latest, err)
	}
	path := "/sessions/" + sid
	if _, err := db.Exec("UPDATE tracking_sessions SET expires_at=now()-interval '1 minute' WHERE id=$1", sid); err != nil {
		t.Fatal(err)
	}
	send("POST", "/positions", token, pulse, 401)
	renewed := send("POST", path+"/renew", access, nil, 200)
	send("POST", "/positions", renewed["tracking_token"].(string), pulse, 200)
	send("POST", "/positions", token, body, 403)
	send("DELETE", path, access, nil, 204)
	send("POST", "/positions", renewed["tracking_token"].(string), body, 403)
	send("POST", "/sessions/history", access, body, 403)
	delivered := send("POST", "/sessions", access, fiber.Map{"order_id": 1}, 200)
	body["sessionId"] = delivered["session_id"]
	points[0] = makePoint(0)
	if _, err := db.Exec("UPDATE orders SET status='entregado' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	restored := false
	defer func() {
		if !restored {
			_, _ = db.Exec("UPDATE orders SET status='en camino' WHERE id=1 AND status='entregado'")
		}
	}()
	restore := func() {
		if _, err := db.Exec("UPDATE orders SET status='en camino' WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	}

	points[1] = makePoint(-2)
	send("POST", "/positions", delivered["tracking_token"].(string), body, 403)
	hist := send("POST", "/sessions/history", access, body, 200)
	again := send("POST", "/sessions/history", access, body, 200)
	if again["duplicates"] != float64(1) {
		t.Fatal("history replay duplicated data")
	}
	restore()
	restored = true
	if hist["saved"] != float64(1) || len(hist["rejected"].([]any)) != 1 {
		t.Fatal(hist)
	}
	final := send("POST", "/sessions", access, fiber.Map{"order_id": 1}, 200)
	send("POST", "/auth/logout", "", fiber.Map{"refresh_token": next["refresh_token"]}, 200)
	send("POST", "/sessions", access, fiber.Map{"order_id": 1}, 401)
	body["sessionId"] = final["session_id"]
	send("POST", "/positions", final["tracking_token"].(string), body, 403)
}

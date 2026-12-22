package routers

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/middleware"
)

type gpsAPI struct {
	db  *sql.DB
	hub *ws.Hub
}
type gpsPoint struct {
	ID                 uuid.UUID
	Lat, Lng, Accuracy *float64
	Speed, Heading     float64
	Timestamp          int64
	Simulated          bool `json:"is_simulated"`
}

func (p gpsPoint) valid(start, now time.Time) bool {
	at := time.UnixMilli(p.Timestamp)
	return p.ID != uuid.Nil && p.Lat != nil && p.Lng != nil && p.Accuracy != nil && !p.Simulated &&
		*p.Lat >= -90 && *p.Lat <= 90 && *p.Lng >= -180 && *p.Lng <= 180 && (*p.Lat != 0 || *p.Lng != 0) &&
		*p.Accuracy >= 0 && *p.Accuracy <= 250 && p.Speed >= 0 && p.Speed <= 140 && p.Heading >= 0 && p.Heading <= 360 &&
		!at.Before(start.Add(-time.Minute)) && !at.After(now.Add(time.Minute))
}
func digestGPS(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }

func (g gpsAPI) session(c fiber.Ctx) error {
	driver := middleware.GetDriverID(c)
	if driver == nil {
		return c.SendStatus(403)
	}
	uid, tenant := middleware.GetUserID(c), middleware.GetTenantID(c)
	tx, err := g.db.BeginTx(c.Context(), nil)
	if err != nil {
		return c.SendStatus(503)
	}
	defer tx.Rollback()
	var oid uint
	login, _ := c.Locals("login_session").(string)
	sid := c.Params("id")
	if sid != "" {
		if _, err := uuid.Parse(sid); err != nil {
			return c.SendStatus(400)
		}
		err = tx.QueryRow("SELECT order_id FROM tracking_sessions WHERE id=$1 AND tenant_id=$2 AND user_id=$3 AND driver_id=$4 AND revoked_at IS NULL AND (login_session_id IS NULL OR login_session_id::text=$5)", sid, tenant, uid, *driver, login).Scan(&oid)
		if err == sql.ErrNoRows {
			return c.SendStatus(403)
		}
		if err != nil {
			return c.SendStatus(503)
		}
	} else {
		var body struct {
			Order uint `json:"order_id"`
		}
		if c.Bind().Body(&body) != nil || body.Order == 0 {
			return c.SendStatus(400)
		}
		oid = body.Order
	}
	var ok bool
	err = tx.QueryRow(`SELECT true FROM orders o JOIN drivers d ON d.id=o.iddriver WHERE o.id=$1 AND o.tenant_id=$2 AND d.id=$3 AND d.iduser=$4 AND d.is_active AND d.tenant_id=o.tenant_id AND o.status IN ('en camino','incidente') FOR UPDATE OF d,o`, oid, tenant, *driver, uid).Scan(&ok)
	if err == sql.ErrNoRows {
		return c.SendStatus(403)
	}
	if err != nil {
		return c.SendStatus(503)
	}
	if sid == "" {
		_, err = tx.Exec("UPDATE tracking_sessions SET revoked_at=now() WHERE tenant_id=$1 AND driver_id=$2 AND revoked_at IS NULL AND (order_id<>$3 OR expires_at<=now() OR login_session_id IS DISTINCT FROM NULLIF($4,'')::uuid)", tenant, *driver, oid, login)
		if err != nil {
			return c.SendStatus(503)
		}
	}
	token := rand.Text() + rand.Text()
	expires := time.Now().UTC().Add(12 * time.Hour)
	if sid == "" {
		err = tx.QueryRow(`INSERT INTO tracking_sessions(id,tenant_id,user_id,driver_id,order_id,token_hash,expires_at,login_session_id) VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::uuid)
 ON CONFLICT(tenant_id,driver_id) WHERE revoked_at IS NULL DO UPDATE SET token_hash=EXCLUDED.token_hash,expires_at=EXCLUDED.expires_at WHERE tracking_sessions.user_id=EXCLUDED.user_id AND tracking_sessions.order_id=EXCLUDED.order_id RETURNING id`, uuid.New(), tenant, uid, *driver, oid, digestGPS(token), expires, login).Scan(&sid)
	} else {
		err = tx.QueryRow("UPDATE tracking_sessions SET token_hash=$1,expires_at=$2 WHERE id=$3 AND revoked_at IS NULL RETURNING id", digestGPS(token), expires, sid).Scan(&sid)
	}
	if err != nil || tx.Commit() != nil {
		return c.SendStatus(503)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"session_id": sid, "tracking_token": token, "expires_at": expires})
}
func (g gpsAPI) close(c fiber.Ctx) error {
	if _, err := uuid.Parse(c.Params("id")); err != nil {
		return c.SendStatus(400)
	}
	_, err := g.db.ExecContext(c.Context(), "UPDATE tracking_sessions SET revoked_at=now() WHERE id=$1 AND tenant_id=$2 AND user_id=$3 AND revoked_at IS NULL", c.Params("id"), middleware.GetTenantID(c), middleware.GetUserID(c))
	if err != nil {
		return c.SendStatus(503)
	}
	return c.SendStatus(204)
}

func (g gpsAPI) positions(c fiber.Ctx) error {
	return g.ingest(c, false)
}

// Historical imports require a live driver login and a server-recorded delivery cutoff.
func (g gpsAPI) history(c fiber.Ctx) error { return g.ingest(c, true) }
func (g gpsAPI) ingest(c fiber.Ctx, history bool) error {
	token, ok := strings.CutPrefix(c.Get("Authorization"), "Bearer ")
	if !ok || len(token) < 32 {
		return c.SendStatus(401)
	}
	var batch struct {
		SessionID uuid.UUID
		Positions []gpsPoint
		Heartbeat bool
	}
	if len(c.Body()) > 256*1024 || c.Bind().Body(&batch) != nil || batch.SessionID == uuid.Nil || (len(batch.Positions) == 0 && (!batch.Heartbeat || history)) || len(batch.Positions) > 200 {
		return c.SendStatus(400)
	}
	tx, err := g.db.BeginTx(c.Context(), nil)
	if err != nil {
		return c.SendStatus(503)
	}
	defer tx.Rollback()
	var tenant, oid, did uint
	var start time.Time
	var status, name string
	var cutoff sql.NullTime
	var expired bool
	const base = `SELECT s.tenant_id,o.id,d.id,s.started_at,o.status,concat_ws(' ',u.name,u.lastname),s.delivered_at,s.expires_at<=now()
 FROM tracking_sessions s JOIN orders o ON o.id=s.order_id AND o.tenant_id=s.tenant_id
 JOIN drivers d ON d.id=o.iddriver AND d.id=s.driver_id JOIN users u ON u.id=d.iduser AND u.id=s.user_id AND u.tenant_id=s.tenant_id
 JOIN tenants t ON t.id=s.tenant_id WHERE s.id=$1
 AND u.role='driver' AND d.is_active AND d.tenant_id=o.tenant_id AND u.is_active AND t.is_active
 AND (s.login_session_id IS NULL OR EXISTS (SELECT 1 FROM refresh_tokens r WHERE r.login_session_id=s.login_session_id AND r.user_id=s.user_id AND r.revoked_at IS NULL AND r.expires_at>now())) `
	filter := `AND s.token_hash=$2 AND s.revoked_at IS NULL AND o.status IN ('en camino','incidente')`
	args := []any{batch.SessionID, digestGPS(token)}
	if history {
		driver := middleware.GetDriverID(c)
		login, _ := c.Locals("login_session").(string)
		if driver == nil || login == "" {
			return c.SendStatus(403)
		}
		filter = `AND o.status='entregado' AND s.delivered_at>now()-interval '24 hours'
 AND s.user_id=$2 AND s.tenant_id=$3 AND s.driver_id=$4 AND s.login_session_id=$5`
		args = []any{batch.SessionID, middleware.GetUserID(c), middleware.GetTenantID(c), *driver, login}
	}
	err = tx.QueryRow(base+filter+" FOR UPDATE OF o,s", args...).Scan(&tenant, &oid, &did, &start, &status, &name, &cutoff, &expired)
	if err == sql.ErrNoRows {
		return c.SendStatus(403)
	}
	if err != nil {
		return c.SendStatus(503)
	}
	if expired && !history {
		return c.SendStatus(401)
	}
	now := time.Now()
	var latest gpsPoint
	var id uint
	count := 0
	if !history {
		_, err = tx.Exec("UPDATE tracking_sessions SET last_seen_at=now() WHERE id=$1 AND (last_seen_at IS NULL OR last_seen_at<now()-interval '20 seconds')", batch.SessionID)
		if err != nil {
			return c.SendStatus(503)
		}
	}
	rejected := make([]uuid.UUID, 0)
	for _, p := range batch.Positions {
		if !p.valid(start, now) || (history && (!cutoff.Valid || time.UnixMilli(p.Timestamp).After(cutoff.Time) || p.Timestamp < start.UnixMilli())) {
			rejected = append(rejected, p.ID)
			continue
		}
		var inserted uint
		err = tx.QueryRow(`INSERT INTO tracks(tenant_id,idorder,session_id,point_id,timestamp,recorded_at,location,accuracy_m,speed_kmh,heading,is_simulated)
 VALUES($1,$2,$3,$4,now(),$5,ST_SetSRID(ST_MakePoint($6,$7),4326)::geography,$8,$9,$10,false)
 ON CONFLICT(session_id,point_id) DO NOTHING RETURNING id`, tenant, oid, batch.SessionID, p.ID, time.UnixMilli(p.Timestamp).UTC(), *p.Lng, *p.Lat, *p.Accuracy, p.Speed*3.6, p.Heading).Scan(&inserted)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return c.SendStatus(503)
		}
		count++
		if p.Timestamp >= latest.Timestamp {
			latest = p
			id = inserted
		}
	}
	var current uint
	if !history && count > 0 {
		err = tx.QueryRow("SELECT id FROM tracks WHERE tenant_id=$1 AND idorder=$2 ORDER BY recorded_at DESC,id DESC LIMIT 1", tenant, oid).Scan(&current)
		if err != nil {
			return c.SendStatus(503)
		}
	}
	if tx.Commit() != nil {
		return c.SendStatus(503)
	}
	if !history && count > 0 && current == id && now.Sub(time.UnixMilli(latest.Timestamp)) < 90*time.Second {
		at := time.UnixMilli(latest.Timestamp).UTC()
		g.hub.BroadcastToOrderInTenant(ws.WebSocketMessage{Type: "track_update", Payload: fiber.Map{"track_id": id, "order_id": oid, "driver_id": did, "driver_name": name, "order_status": status, "latitude": latest.Lat, "longitude": latest.Lng, "timestamp": at, "recorded_at": at, "speed_kmh": latest.Speed * 3.6}}, oid, tenant)
	}
	return c.JSON(fiber.Map{"saved": count, "duplicates": len(batch.Positions) - count - len(rejected), "rejected": rejected})
}

package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"log"
	"os"
	"time"
)

type bus struct {
	client         *redis.Client
	origin, prefix string
}
type envelope struct {
	Origin        string
	Order, Tenant uint
	Role          string
	Data          json.RawMessage
}

func (h *Hub) Connect(ctx context.Context) {
	raw := os.Getenv("REDIS_URL")
	if raw == "" {
		return
	}
	opt, err := redis.ParseURL(raw)
	if err != nil {
		log.Print("REDIS_URL inválida, usando PostgreSQL y eventos locales")
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opt.MaxRetries = -1
	opt.DialTimeout = time.Second
	opt.ReadTimeout = time.Second
	opt.WriteTimeout = time.Second
	opt.ContextTimeoutEnabled = true
	b := &bus{redis.NewClient(opt), uuid.NewString(), "pt:" + os.Getenv("APP_ENV") + ":"}
	h.bus = b
	sub := b.client.Subscribe(ctx, b.prefix+"events")
	go func() {
		defer b.client.Close()
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-ch:
				if !ok {
					return
				}
				var e envelope
				if json.Unmarshal([]byte(m.Payload), &e) != nil || e.Origin == b.origin || e.Tenant == 0 {
					continue
				}
				if e.Role == "!suspend" {
					h.disconnectLocal(e.Tenant)
				} else if e.Role != "" {
					h.roleLocal(e.Data, e.Role, e.Tenant)
				} else if e.Order != 0 {
					h.orderLocal(e.Data, e.Order, e.Tenant)
				}
			}
		}
	}()
}
func (h *Hub) BroadcastToOrderInTenant(m any, o, t uint) {
	h.orderLocal(m, o, t)
	h.publish(m, o, t, "")
}
func (h *Hub) BroadcastToRoleInTenant(m any, r string, t uint) {
	h.roleLocal(m, r, t)
	h.publish(m, 0, t, r)
}
func (h *Hub) DisconnectTenant(t uint) { h.disconnectLocal(t); h.publish(nil, 0, t, "!suspend") }

type location struct {
	Lat   float64   `json:"latitude"`
	Lng   float64   `json:"longitude"`
	At    time.Time `json:"timestamp"`
	Speed *float64  `json:"speed_kmh,omitempty"`
}

func (b *bus) key(t, o uint) string { return fmt.Sprintf("%st:%d:o:%d:last", b.prefix, t, o) }

const recent = `local old=redis.call('GET',KEYS[1])
if not old or cjson.decode(old).at < tonumber(ARGV[1]) then
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[3]) end return 1`

type cached struct {
	At    int64    `json:"at"`
	Point location `json:"point"`
}

func (h *Hub) publish(m any, o, t uint, r string) {
	b := h.bus
	if b == nil || t == 0 {
		return
	}
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	payload, _ := json.Marshal(envelope{b.origin, o, t, r, data})
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	pipe := b.client.Pipeline()
	var event struct {
		Type    string
		Payload location
	}
	if json.Unmarshal(data, &event) == nil && event.Type == "track_update" {
		p := event.Payload
		ttl := time.Until(p.At.Add(90 * time.Second)).Milliseconds()
		if ttl > 0 {
			value, _ := json.Marshal(cached{p.At.UnixMicro(), p})
			pipe.Eval(ctx, recent, []string{b.key(t, o)}, p.At.UnixMicro(), value, min(ttl, 90000))
		}
	}
	pipe.Publish(ctx, b.prefix+"events", payload)
	if _, err = pipe.Exec(ctx); err != nil {
		log.Print("Redis no disponible para difusión, evento entregado localmente")
	}
}

func (h *Hub) PublicPlans(next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		b := h.bus
		if b == nil {
			return next(c)
		}
		key := b.prefix + "plans:public"
		if body, err := b.client.Get(c.Context(), key).Bytes(); err == nil {
			c.Type("json")
			return c.Send(body)
		}
		if err := next(c); err != nil {
			return err
		}
		if c.Response().StatusCode() == 200 {
			b.client.Set(c.Context(), key, c.Response().Body(), 5*time.Minute)
		}
		return nil
	}
}

// Only request order IDs already authorized by the SQL snapshot.
func (h *Hub) Locations(ctx context.Context, orders map[uint]uint) (map[uint]location, error) {
	result := map[uint]location{}
	var keys []string
	var ids []uint
	if h.bus != nil {
		for id, t := range orders {
			keys = append(keys, h.bus.key(t, id))
			ids = append(ids, id)
		}
		if len(keys) > 0 {
			values, _ := h.bus.client.MGet(ctx, keys...).Result()
			for i, v := range values {
				var p cached
				if raw, ok := v.(string); ok && json.Unmarshal([]byte(raw), &p) == nil && time.Since(p.Point.At) < 90*time.Second {
					result[ids[i]] = p.Point
				}
			}
		}
	}
	var missing []int64
	for id := range orders {
		if _, ok := result[id]; !ok {
			missing = append(missing, int64(id))
		}
	}
	if len(missing) == 0 {
		return result, nil
	}
	rows, err := h.db.QueryContext(ctx, `SELECT o.id,ST_Y(t.location::geometry),ST_X(t.location::geometry),t.recorded_at,t.speed_kmh FROM orders o JOIN LATERAL
 (SELECT location,recorded_at,speed_kmh FROM tracks WHERE tenant_id=o.tenant_id AND idorder=o.id ORDER BY recorded_at DESC,id DESC LIMIT 1) t ON true WHERE o.id=ANY($1)`, pq.Array(missing))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint
		var p location
		if err = rows.Scan(&id, &p.Lat, &p.Lng, &p.At, &p.Speed); err != nil {
			return nil, err
		}
		result[id] = p
	}
	return result, rows.Err()
}

// LimitLogin shares the login/refresh budget across replicas. The in-process
// limiter remains active when Redis is unavailable.
func (h *Hub) LimitLogin(next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		if h.bus != nil {
			const increment = `local n=redis.call('INCR',KEYS[1])
 if n==1 then redis.call('EXPIRE',KEYS[1],60) end return n`
			count, err := h.bus.client.Eval(c.Context(), increment, []string{h.bus.prefix + "login:" + c.IP()}).Int64()
			if err == nil && count > 20 {
				c.Set("Retry-After", "60")
				return c.Status(429).JSON(fiber.Map{"error": "rate_limit_exceeded", "message": "Demasiados intentos. Intenta de nuevo en un minuto."})
			}
		}
		return next(c)
	}
}

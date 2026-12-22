package ws

import (
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"sync"

	"protrack-backend/internal/externalServices/auth"

	"github.com/gofiber/fiber/v3"
	"github.com/saveblush/gofiber3-contrib/websocket"
)

type WebSocketMessage struct {
	Type    string      `json:"type"`
	Payload interface{} `json:"payload"`
}

type Hub struct {
	bus        *bus
	clients    map[*Client]struct{}
	register   chan *Client
	unregister chan *Client
	mu         sync.RWMutex
	jwtService *auth.JWTService
	origins    []string
	db         *sql.DB
}

func NewHub(jwtService *auth.JWTService, allowedOrigins []string, db ...*sql.DB) *Hub {
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{"*"}
	}
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &Hub{
		clients:    make(map[*Client]struct{}),
		register:   make(chan *Client, 64),
		unregister: make(chan *Client, 64),
		jwtService: jwtService,
		origins:    allowedOrigins,
		db:         conn,
	}
}

func (hub *Hub) isTokenAllowed(claims *auth.UserClaims) bool {
	if claims == nil || claims.TenantID == 0 {
		return false
	}
	// Reject refresh tokens on WebSocket upgrade/auth
	if claims.TokenType != auth.TokenTypeAccess && claims.TokenType != auth.TokenTypeTracking {
		return false
	}
	if hub.db != nil && claims.TokenType != auth.TokenTypeTracking && claims.UserID > 0 {
		var uActive, tActive bool
		var role string
		err := hub.db.QueryRow(`
			SELECT COALESCE(u.is_active, false), COALESCE(t.is_active, false), u.role
			FROM users u JOIN tenants t ON t.id = u.tenant_id
			WHERE u.id = $1 AND u.tenant_id=$2 AND u.role=$3 AND ($4='' OR EXISTS(SELECT 1 FROM refresh_tokens WHERE login_session_id=NULLIF($4,'')::uuid AND user_id=u.id AND revoked_at IS NULL AND expires_at>now()))
        `, claims.UserID, claims.TenantID, claims.Role, claims.LoginSession).Scan(&uActive, &tActive, &role)
		if err != nil || !uActive {
			return false
		}
		if !tActive && !strings.EqualFold(role, "superadmin") {
			return false
		}
	}
	return true
}

func (hub *Hub) canClientSubscribeOrder(c *Client, orderID uint) bool {
	if hub.db == nil || orderID == 0 {
		// Without DB handle (tests), non-driver/non-client rely on tenant check in canReceiveOrder
		return c.role != "driver"
	}
	var orderTenant uint
	var orderDriver sql.NullInt64
	if err := hub.db.QueryRow(`SELECT tenant_id, iddriver FROM orders WHERE id = $1`, orderID).Scan(&orderTenant, &orderDriver); err != nil {
		return false
	}
	if c.role == "superadmin" {
		return true
	}
	if c.tenantID == 0 || orderTenant != c.tenantID {
		return false
	}
	if c.role == "driver" {
		return c.driverID != nil && orderDriver.Valid && uint(orderDriver.Int64) == *c.driverID
	}
	return c.role == "admin" || c.role == "coord"
}

func (hub *Hub) HandleWebSocketConnection(ctx fiber.Ctx) error {
	if !websocket.IsWebSocketUpgrade(ctx) {
		return fiber.NewError(fiber.StatusUpgradeRequired, "Se requiere WebSocket upgrade")
	}

	// Authenticate before upgrade when token is supplied via query string, header, or cookie
	token := strings.TrimSpace(ctx.Query("token"))
	if token == "" {
		authHeader := ctx.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimPrefix(authHeader, "Bearer ")
		}
	}
	if token == "" {
		token = ctx.Cookies("protrack_token")
	}

	var preClaims *auth.UserClaims
	if token != "" && hub.jwtService != nil {
		claims, err := hub.jwtService.ValidateToken(token)
		if err != nil || !hub.isTokenAllowed(claims) {
			return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_token",
				"message": "Token WebSocket inválido, expirado o de empresa suspendida",
			})
		}
		preClaims = claims
	}

	return websocket.New(func(c *websocket.Conn) {
		client := NewClient(c, hub)
		if addr := c.RemoteAddr(); addr != nil {
			client.id = addr.String()
		}
		if preClaims != nil {
			client.applyVerifiedClaims(preClaims)
		}

		hub.register <- client

		welcomeMsg := WebSocketMessage{
			Type: "connected",
			Payload: map[string]interface{}{
				"message":       "WebSocket connected successfully",
				"authenticated": preClaims != nil,
				"role":          client.getRole(),
			},
		}
		if data, err := json.Marshal(welcomeMsg); err == nil {
			client.enqueue(data)
		}

		go client.WritePump()
		client.ReadPump()
	}, websocket.Config{
		Origins: hub.origins,
	})(ctx)
}

func (hub *Hub) Run() {
	for {
		select {
		case client := <-hub.register:
			hub.onConnect(client)
		case client := <-hub.unregister:
			hub.onDisconnect(client)
		}
	}
}

func (hub *Hub) onConnect(client *Client) {
	hub.mu.Lock()
	hub.clients[client] = struct{}{}
	hub.mu.Unlock()
}

func (hub *Hub) onDisconnect(client *Client) {
	hub.mu.Lock()
	if _, ok := hub.clients[client]; ok {
		delete(hub.clients, client)
	}
	hub.mu.Unlock()
	client.closeSend()
}

func (hub *Hub) enqueueOrDrop(client *Client, data []byte) {
	if !client.enqueue(data) {
		go func(cl *Client) {
			hub.unregister <- cl
		}(client)
	}
}

// BroadcastToOrderInTenant sends a message strictly to authenticated superadmin
// and to authorized admins/coordinators/drivers/clients inside tenantID.
// Fails closed if tenantID == 0 (only superadmin receives).
func (hub *Hub) orderLocal(message interface{}, orderID uint, tenantID uint) {
	data, err := json.Marshal(message)
	if err != nil {
		log.Println("marshal broadcast error:", err)
		return
	}

	hub.mu.RLock()
	targets := make([]*Client, 0, len(hub.clients))
	for client := range hub.clients {
		if client.canReceiveOrder(orderID, tenantID) {
			targets = append(targets, client)
		}
	}
	hub.mu.RUnlock()

	for _, client := range targets {
		if hub.db != nil && client.getRole() == "driver" {
			client.mu.RLock()
			did := client.driverID
			client.mu.RUnlock()
			var ok bool
			if did == nil || hub.db.QueryRow("SELECT EXISTS(SELECT 1 FROM orders WHERE id=$1 AND tenant_id=$2 AND iddriver=$3)", orderID, tenantID, *did).Scan(&ok) != nil || !ok {
				continue
			}
		}
		hub.enqueueOrDrop(client, data)
	}
}

// BroadcastToRoleInTenant sends a message strictly to clients of the specified role within tenantID.
// If tenantID == 0, only superadmin receives.
func (hub *Hub) roleLocal(message interface{}, role string, tenantID uint) {
	data, err := json.Marshal(message)
	if err != nil {
		log.Println("marshal broadcast error:", err)
		return
	}

	hub.mu.RLock()
	targets := make([]*Client, 0, len(hub.clients))
	for client := range hub.clients {
		if client.canReceiveRoleInTenant(role, tenantID) {
			targets = append(targets, client)
		}
	}
	hub.mu.RUnlock()

	for _, client := range targets {
		hub.enqueueOrDrop(client, data)
	}
}

// DisconnectTenant forcibly drops all connected WebSocket clients belonging to a suspended tenant.
func (hub *Hub) disconnectLocal(tenantID uint) {
	if tenantID == 0 {
		return
	}
	hub.mu.RLock()
	var targets []*Client
	for cl := range hub.clients {
		cl.mu.RLock()
		match := cl.tenantID == tenantID && cl.role != "superadmin"
		cl.mu.RUnlock()
		if match {
			targets = append(targets, cl)
		}
	}
	hub.mu.RUnlock()

	for _, cl := range targets {
		_ = cl.conn.Close()
		hub.unregister <- cl
	}
}

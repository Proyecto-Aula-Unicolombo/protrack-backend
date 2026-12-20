package ws

import (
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
	clients    map[*Client]struct{}
	register   chan *Client
	unregister chan *Client
	mu         sync.RWMutex
	jwtService *auth.JWTService
	origins    []string
}

func NewHub(jwtService *auth.JWTService, allowedOrigins []string) *Hub {
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{"*"}
	}
	return &Hub{
		clients:    make(map[*Client]struct{}),
		register:   make(chan *Client, 64),
		unregister: make(chan *Client, 64),
		jwtService: jwtService,
		origins:    allowedOrigins,
	}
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
		if err != nil {
			return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error":   "invalid_token",
				"message": "Token WebSocket inválido o expirado",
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

// BroadcastToOrder sends a message to authenticated admins/coordinators of the same tenant
// and to verified clients/drivers authorized to observe this specific orderID.
func (hub *Hub) BroadcastToOrder(message interface{}, orderID uint) {
	hub.BroadcastToOrderInTenant(message, orderID, 0)
}

func (hub *Hub) BroadcastToOrderInTenant(message interface{}, orderID uint, tenantID uint) {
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
		hub.enqueueOrDrop(client, data)
	}
}

func (hub *Hub) BroadcastToRole(message interface{}, role string) {
	data, err := json.Marshal(message)
	if err != nil {
		log.Println("marshal broadcast error:", err)
		return
	}

	hub.mu.RLock()
	targets := make([]*Client, 0, len(hub.clients))
	for client := range hub.clients {
		if client.getRole() == role {
			targets = append(targets, client)
		}
	}
	hub.mu.RUnlock()

	for _, client := range targets {
		hub.enqueueOrDrop(client, data)
	}
}

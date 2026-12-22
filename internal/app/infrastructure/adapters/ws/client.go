package ws

import (
	"encoding/json"
	"log"
	"sync"
	"time"

	"protrack-backend/internal/externalServices/auth"

	"github.com/saveblush/gofiber3-contrib/websocket"
)

const (
	writeWait      = 30 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 4096
)

type Client struct {
	hub             *Hub
	id              string
	conn            *websocket.Conn
	send            chan []byte
	closeOnce       sync.Once
	closed          bool
	mu              sync.RWMutex
	claims          *auth.UserClaims
	authenticated   bool
	role            string // verified server-side: "superadmin", "admin", "coord", "driver", "sender", "client"
	tenantID        uint
	userID          uint
	driverID        *uint
	allowedOrderIDs map[uint]struct{} // enforced for "client" role
	orderIDs        map[uint]struct{} // active subscriptions
}

func NewClient(conn *websocket.Conn, hub *Hub) *Client {
	return &Client{
		conn:            conn,
		send:            make(chan []byte, 256),
		hub:             hub,
		allowedOrderIDs: make(map[uint]struct{}),
		orderIDs:        make(map[uint]struct{}),
	}
}

func (c *Client) applyVerifiedClaims(claims *auth.UserClaims) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claims = claims
	c.orderIDs = make(map[uint]struct{})
	c.allowedOrderIDs = make(map[uint]struct{})
	c.authenticated = true
	c.role = claims.Role
	c.tenantID = claims.TenantID
	c.userID = claims.UserID
	c.driverID = claims.DriverID
	if claims.OrderID != nil && *claims.OrderID > 0 {
		c.allowedOrderIDs[*claims.OrderID] = struct{}{}
		c.orderIDs[*claims.OrderID] = struct{}{}
	}
}

func (c *Client) getRole() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.role
}

// canReceiveOrder fails closed on missing tenantID (only superadmin bypasses).
func (c *Client) canReceiveOrder(orderID uint, tenantID uint) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.authenticated {
		return false
	}
	if c.role == "superadmin" {
		return true
	}
	if tenantID == 0 || c.tenantID == 0 || c.tenantID != tenantID {
		return false
	}
	switch c.role {
	case "admin", "coord":
		return true
	case "client":
		_, allowed := c.allowedOrderIDs[orderID]
		_, sub := c.orderIDs[orderID]
		return allowed && sub
	case "driver":
		_, sub := c.orderIDs[orderID]
		return sub
	default:
		return false
	}
}

func (c *Client) canReceiveRoleInTenant(role string, tenantID uint) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.authenticated {
		return false
	}
	if c.role == "superadmin" && role == "superadmin" {
		return true
	}
	if tenantID == 0 || c.tenantID == 0 || c.tenantID != tenantID {
		return false
	}
	return c.role == role
}

func (c *Client) enqueue(data []byte) bool {
	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()
	if closed {
		return false
	}
	select {
	case c.send <- data:
		return true
	default:
		return false
	}
}

func (c *Client) closeSend() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.send)
	})
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case message, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			w, err := c.conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			_, _ = w.Write(message)
			if err := w.Close(); err != nil {
				return
			}
		case <-ticker.C:
			c.mu.RLock()
			claims := c.claims
			c.mu.RUnlock()
			if claims != nil && (claims.Valid() != nil || !c.hub.isTokenAllowed(claims)) {
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

type ClientMessage struct {
	Type     string `json:"type"`
	Token    string `json:"token,omitempty"`
	OrderIDs []uint `json:"order_ids,omitempty"`
}

func (c *Client) ReadPump() {
	defer func() {
		c.hub.unregister <- c
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("[WS] read error: %v", err)
			}
			break
		}

		var clientMsg ClientMessage
		if err := json.Unmarshal(message, &clientMsg); err != nil {
			continue
		}

		switch clientMsg.Type {
		case "auth", "subscribe":
			// Authenticate if token provided in message
			if clientMsg.Token != "" && c.hub.jwtService != nil {
				claims, err := c.hub.jwtService.ValidateToken(clientMsg.Token)
				if err != nil || !c.hub.isTokenAllowed(claims) {
					resp, _ := json.Marshal(WebSocketMessage{
						Type:    "error",
						Payload: map[string]string{"message": "Invalid, expired or disallowed token"},
					})
					c.enqueue(resp)
					continue
				}
				c.applyVerifiedClaims(claims)
			}

			c.mu.RLock()
			isAuth := c.authenticated
			role := c.role
			c.mu.RUnlock()
			if !isAuth {
				resp, _ := json.Marshal(WebSocketMessage{
					Type:    "error",
					Payload: map[string]string{"message": "Authentication required before subscribing"},
				})
				c.enqueue(resp)
				continue
			}

			// Verify order ownership/tenant before adding subscriptions
			var denied []uint
			if len(clientMsg.OrderIDs) > 0 {
				allowedList := make([]uint, 0, len(clientMsg.OrderIDs))
				for _, oid := range clientMsg.OrderIDs {
					if role == "client" {
						c.mu.RLock()
						_, allowed := c.allowedOrderIDs[oid]
						c.mu.RUnlock()
						if allowed {
							allowedList = append(allowedList, oid)
						} else {
							denied = append(denied, oid)
						}
					} else if c.hub.canClientSubscribeOrder(c, oid) {
						allowedList = append(allowedList, oid)
					} else {
						denied = append(denied, oid)
					}
				}
				c.mu.Lock()
				for _, oid := range allowedList {
					c.orderIDs[oid] = struct{}{}
				}
				c.mu.Unlock()
			}

			ack, _ := json.Marshal(WebSocketMessage{
				Type:    "subscribed",
				Payload: map[string]interface{}{"role": role, "denied_order_ids": denied},
			})
			c.enqueue(ack)

		case "unsubscribe":
			c.mu.Lock()
			c.orderIDs = make(map[uint]struct{})
			c.mu.Unlock()
		}
	}
}

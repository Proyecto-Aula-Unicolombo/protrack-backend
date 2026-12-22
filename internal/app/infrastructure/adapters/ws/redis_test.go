package ws

import (
	"github.com/google/uuid"
	"os"
	"testing"
	"time"
)

func TestRedisFanout(t *testing.T) {
	if os.Getenv("GPS_TEST_DSN") == "" || os.Getenv("REDIS_URL") == "" {
		t.Skip("requires isolated Redis")
	}
	t.Setenv("APP_ENV", uuid.NewString())
	a, b := NewHub(nil, nil), NewHub(nil, nil)
	local, remote, other := NewClient(nil, a), NewClient(nil, b), NewClient(nil, b)
	for _, c := range []*Client{local, remote, other} {
		c.authenticated = true
		c.role = "admin"
		c.tenantID = 1
		c.hub.clients[c] = struct{}{}
	}
	other.tenantID = 2
	a.Connect(t.Context())
	b.Connect(t.Context())
	for i := 0; i < 40; i++ {
		n, err := a.bus.client.PubSubNumSub(t.Context(), a.bus.prefix+"events").Result()
		if err != nil {
			t.Fatal(err)
		}
		if n[a.bus.prefix+"events"] == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	a.BroadcastToOrderInTenant(WebSocketMessage{Type: "delivery_update"}, 42, 1)
	select {
	case <-remote.send:
	case <-time.After(2 * time.Second):
		t.Fatal("missing remote event")
	}
	time.Sleep(50 * time.Millisecond)
	if len(local.send) != 1 || len(remote.send) != 0 || len(other.send) != 0 {
		t.Fatal("duplicate or cross-tenant broadcast")
	}
}

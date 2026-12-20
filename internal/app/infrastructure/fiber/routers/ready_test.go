package routers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"protrack-backend/internal/app/infrastructure/config"

	"github.com/gofiber/fiber/v3"
)

func TestReadyEndpointQueueProviders(t *testing.T) {
	cases := []struct {
		name           string
		deps           RouterDeps
		wantProvider   string
		wantQueueOK    bool
		wantRabbitMQOK bool
	}{
		{
			name: "sqs healthy",
			deps: RouterDeps{
				Cfg:           &config.Config{AppEnv: "test", JWTSecret: "test-secret"},
				QueueProvider: "sqs",
				QueueHealthy:  func() bool { return true },
				RabbitHealthy: func() bool { return false },
			},
			wantProvider:   "sqs",
			wantQueueOK:    true,
			wantRabbitMQOK: false,
		},
		{
			name: "sqs degraded with nil rabbit func",
			deps: RouterDeps{
				Cfg:           &config.Config{AppEnv: "test", JWTSecret: "test-secret"},
				QueueProvider: "sqs",
				QueueHealthy:  func() bool { return false },
			},
			wantProvider:   "sqs",
			wantQueueOK:    false,
			wantRabbitMQOK: false,
		},
		{
			name: "direct mode",
			deps: RouterDeps{
				Cfg:           &config.Config{AppEnv: "test", JWTSecret: "test-secret"},
				QueueProvider: "direct",
				QueueHealthy:  func() bool { return true },
				RabbitHealthy: func() bool { return false },
			},
			wantProvider:   "direct",
			wantQueueOK:    true,
			wantRabbitMQOK: false,
		},
		{
			name: "default rabbitmq",
			deps: RouterDeps{
				Cfg: &config.Config{AppEnv: "test", JWTSecret: "test-secret"},
			},
			wantProvider:   "rabbitmq",
			wantQueueOK:    true,
			wantRabbitMQOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			SetupRouters(app, tc.deps)
			req := httptest.NewRequest(http.MethodGet, "/ready", nil)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 with nil db, got %d", resp.StatusCode)
			}
			var body struct {
				Status        string `json:"status"`
				Postgres      bool   `json:"postgres"`
				QueueProvider string `json:"queue_provider"`
				Queue         bool   `json:"queue"`
				RabbitMQ      bool   `json:"rabbitmq"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body.Status != "degraded" || body.Postgres {
				t.Fatalf("unexpected db fields: %+v", body)
			}
			if body.QueueProvider != tc.wantProvider || body.Queue != tc.wantQueueOK || body.RabbitMQ != tc.wantRabbitMQOK {
				t.Fatalf("got provider=%q queue=%v rabbitmq=%v; want %q %v %v",
					body.QueueProvider, body.Queue, body.RabbitMQ,
					tc.wantProvider, tc.wantQueueOK, tc.wantRabbitMQOK)
			}
		})
	}
}

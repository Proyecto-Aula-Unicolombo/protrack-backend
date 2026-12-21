package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"
)

var ErrMissingTenantID = errors.New("tenant_id is required for outbox event")

type Publisher interface {
	PublishRaw(routingKey string, body []byte) error
}

type OutboxService struct {
	db        *sql.DB
	publisher Publisher
}

func NewOutboxService(db *sql.DB, publisher Publisher) *OutboxService {
	return &OutboxService{db: db, publisher: publisher}
}

// EnqueueTx writes an event inside an existing SQL transaction for guaranteed delivery.
func (o *OutboxService) EnqueueTx(tx *sql.Tx, tenantID uint, eventType, routingKey string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if tenantID == 0 {
		return ErrMissingTenantID
	}
	_, err = tx.Exec(`
		INSERT INTO outbox_events (tenant_id, event_type, routing_key, payload, status)
		VALUES ($1, $2, $3, $4, 'pending')
	`, tenantID, eventType, routingKey, body)
	return err
}

func (o *OutboxService) Enqueue(tenantID uint, eventType, routingKey string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if tenantID == 0 {
		return ErrMissingTenantID
	}
	_, err = o.db.Exec(`
		INSERT INTO outbox_events (tenant_id, event_type, routing_key, payload, status)
		VALUES ($1, $2, $3, $4, 'pending')
	`, tenantID, eventType, routingKey, body)
	return err
}

// StartWorker polls pending/failed outbox_events and publishes them with exponential backoff.
func (o *OutboxService) StartWorker(ctx context.Context) {
	if o == nil || o.db == nil || o.publisher == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				o.flushBatch()
			}
		}
	}()
	log.Println("[OUTBOX] Worker transaccional iniciado")
}

func (o *OutboxService) flushBatch() {
	rows, err := o.db.Query(`
		SELECT id, tenant_id, routing_key, payload, attempts, max_attempts
		FROM outbox_events
		WHERE status IN ('pending', 'failed')
		  AND next_retry_at <= CURRENT_TIMESTAMP
		ORDER BY id ASC
		LIMIT 25
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	type row struct {
		id          int64
		tenantID    uint
		routingKey  string
		payload     []byte
		attempts    int
		maxAttempts int
	}

	var batch []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.tenantID, &r.routingKey, &r.payload, &r.attempts, &r.maxAttempts); err == nil {
			batch = append(batch, r)
		}
	}

	for _, r := range batch {
		if err := o.publisher.PublishRaw(r.routingKey, r.payload); err != nil {
			nextAttempts := r.attempts + 1
			status := "failed"
			if nextAttempts >= r.maxAttempts {
				status = "dead"
			}
			backoffSec := (1 << nextAttempts) * 5
			_, _ = o.db.Exec(`
				UPDATE outbox_events
				SET status = $1, attempts = $2, last_error = $3,
				    next_retry_at = CURRENT_TIMESTAMP + ($4 || ' seconds')::interval
				WHERE id = $5
			`, status, nextAttempts, err.Error(), backoffSec, r.id)
			continue
		}

		_, _ = o.db.Exec(`
			UPDATE outbox_events
			SET status = 'published', published_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`, r.id)
	}
}

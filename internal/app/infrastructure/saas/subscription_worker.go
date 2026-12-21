package saas

import (
	"context"
	"database/sql"
	"log"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/middleware"
	"time"
)

// SubscriptionSweepResult reports counts processed in a single expiration sweep.
type SubscriptionSweepResult struct {
	TrialsMovedToPastDue int `json:"trials_moved_to_past_due"`
	CanceledCount        int `json:"canceled_count"`
	SuspendedCount       int `json:"suspended_count"`
}

// SubscriptionWorker transitions expired trials, cancels opted-out subscriptions,
// and suspends past-due tenants after a configurable grace period (default 3 days).
type SubscriptionWorker struct {
	db          *sql.DB
	hub         *ws.Hub
	gracePeriod time.Duration
}

func NewSubscriptionWorker(db *sql.DB, hub *ws.Hub) *SubscriptionWorker {
	return &SubscriptionWorker{
		db:          db,
		hub:         hub,
		gracePeriod: 3 * 24 * time.Hour,
	}
}

func (w *SubscriptionWorker) Start(ctx context.Context, interval time.Duration) {
	if w == nil || w.db == nil {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	go func() {
		// Initial sweep at startup + periodic tick
		if res, err := w.ProcessOnce(ctx); err == nil && (res.TrialsMovedToPastDue > 0 || res.CanceledCount > 0 || res.SuspendedCount > 0) {
			log.Printf("[SAAS-WORKER] sweep: past_due=%d canceled=%d suspended=%d", res.TrialsMovedToPastDue, res.CanceledCount, res.SuspendedCount)
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if res, err := w.ProcessOnce(ctx); err != nil {
					log.Printf("[SAAS-WORKER] error: %v", err)
				} else if res.TrialsMovedToPastDue > 0 || res.CanceledCount > 0 || res.SuspendedCount > 0 {
					log.Printf("[SAAS-WORKER] sweep: past_due=%d canceled=%d suspended=%d", res.TrialsMovedToPastDue, res.CanceledCount, res.SuspendedCount)
				}
			}
		}
	}()
	log.Println("[SAAS-WORKER] Monitor de expiración de trials y suscripciones iniciado")
}

// ProcessOnce runs one deterministic expiration sweep (never suspends root tenant #1).
func (w *SubscriptionWorker) ProcessOnce(ctx context.Context) (SubscriptionSweepResult, error) {
	var res SubscriptionSweepResult
	if w == nil || w.db == nil {
		return res, nil
	}

	// 1. Expired trials -> past_due (grace period active)
	if r, err := w.db.ExecContext(ctx, `
		UPDATE tenant_subscriptions
		SET status = 'past_due', updated_at = CURRENT_TIMESTAMP
		WHERE tenant_id <> 1
		  AND status = 'trialing'
		  AND current_period_end <= CURRENT_TIMESTAMP
	`); err != nil {
		return res, err
	} else {
		n, _ := r.RowsAffected()
		res.TrialsMovedToPastDue = int(n)
	}

	// 2. Active subscriptions marked cancel_at_period_end -> canceled + suspend tenant
	rowsCancel, err := w.db.QueryContext(ctx, `
		UPDATE tenant_subscriptions
		SET status = 'canceled', updated_at = CURRENT_TIMESTAMP
		WHERE tenant_id <> 1
		  AND status = 'active'
		  AND cancel_at_period_end = true
		  AND current_period_end <= CURRENT_TIMESTAMP
		RETURNING tenant_id
	`)
	if err != nil {
		return res, err
	}
	var canceledIDs []uint
	for rowsCancel.Next() {
		var tid uint
		if rowsCancel.Scan(&tid) == nil {
			canceledIDs = append(canceledIDs, tid)
		}
	}
	_ = rowsCancel.Close()
	for _, tid := range canceledIDs {
		w.suspendTenant(ctx, tid, "Suscripción cancelada al cierre del periodo")
	}
	res.CanceledCount = len(canceledIDs)

	// 3. Past-due subscriptions beyond grace period -> suspended + deactivate tenant
	graceHours := int(w.gracePeriod.Hours())
	rowsSusp, err := w.db.QueryContext(ctx, `
		UPDATE tenant_subscriptions
		SET status = 'suspended', updated_at = CURRENT_TIMESTAMP
		WHERE tenant_id <> 1
		  AND status = 'past_due'
		  AND (current_period_end + ($1 || ' hours')::interval) <= CURRENT_TIMESTAMP
		RETURNING tenant_id
	`, graceHours)
	if err != nil {
		return res, err
	}
	var suspendedIDs []uint
	for rowsSusp.Next() {
		var tid uint
		if rowsSusp.Scan(&tid) == nil {
			suspendedIDs = append(suspendedIDs, tid)
		}
	}
	_ = rowsSusp.Close()
	for _, tid := range suspendedIDs {
		w.suspendTenant(ctx, tid, "Suscripción vencida tras periodo de gracia")
	}
	res.SuspendedCount = len(suspendedIDs)

	return res, nil
}

func (w *SubscriptionWorker) suspendTenant(ctx context.Context, tenantID uint, reason string) {
	_, _ = w.db.ExecContext(ctx, `
		UPDATE tenants
		SET is_active = false, suspended_at = CURRENT_TIMESTAMP, suspended_reason = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND id <> 1
	`, tenantID, reason)
	_, _ = w.db.ExecContext(ctx, `
		UPDATE refresh_tokens SET revoked_at = CURRENT_TIMESTAMP
		WHERE tenant_id = $1 AND revoked_at IS NULL
	`, tenantID)
	middleware.InvalidateTenantAuthCache(tenantID)
	if w.hub != nil {
		w.hub.DisconnectTenant(tenantID)
	}
}

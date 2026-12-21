package tenanttx

import (
	"context"
	"database/sql"
	"fmt"
	"protrack-backend/internal/app/domain/tenantctx"
	"strconv"
)

// ApplyScope sets transaction-local PostgreSQL GUCs used by Row-Level Security policies.
func ApplyScope(ctx context.Context, tx *sql.Tx, scope tenantctx.Scope) error {
	tid, isGlobal := scope.EffectiveTenantID()
	isSuperStr := "false"
	if scope.IsSuperAdmin && isGlobal {
		isSuperStr = "true"
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.is_superadmin', $1, true)`, isSuperStr); err != nil {
		return fmt.Errorf("set app.is_superadmin: %w", err)
	}
	tidStr := ""
	if tid > 0 {
		tidStr = strconv.FormatUint(uint64(tid), 10)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidStr); err != nil {
		return fmt.Errorf("set app.current_tenant_id: %w", err)
	}
	return nil
}

// WithTx executes fn inside a PostgreSQL transaction scoped to tenantctx.Scope (enforcing RLS GUCs).
func WithTx(ctx context.Context, db *sql.DB, scope tenantctx.Scope, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ApplyScope(ctx, tx, scope); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

package saas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrPackageQuotaExceeded = errors.New("límite mensual de paquetes del plan alcanzado")
	ErrDriverQuotaExceeded  = errors.New("límite de conductores del plan alcanzado")
	ErrStorageQuotaExceeded = errors.New("límite de almacenamiento del plan alcanzado")
	ErrFeatureDisabled      = errors.New("esta funcionalidad no está incluida en el plan actual")
	ErrTenantSuspended      = errors.New("la empresa se encuentra suspendida")
)

type QuotaService struct {
	db *sql.DB
}

func NewQuotaService(db *sql.DB) *QuotaService {
	return &QuotaService{db: db}
}

// CheckPackageQuota verifies tenant is active and within monthly_package_limit.
func (q *QuotaService) CheckPackageQuota(ctx context.Context, tenantID uint, addCount int) error {
	if q == nil || q.db == nil || tenantID == 0 {
		return nil
	}
	var limit int
	var active bool
	if err := q.db.QueryRowContext(ctx, `
		SELECT monthly_package_limit, COALESCE(is_active, false)
		FROM tenants WHERE id = $1
	`, tenantID).Scan(&limit, &active); err != nil {
		return err
	}
	if !active {
		return ErrTenantSuspended
	}
	if limit <= 0 {
		return nil // 0 = unlimited
	}
	var used int
	if err := q.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM packages
		WHERE tenant_id = $1 AND created_at >= date_trunc('month', CURRENT_TIMESTAMP)
	`, tenantID).Scan(&used); err != nil {
		return err
	}
	if used+addCount > limit {
		return fmt.Errorf("%w (%d/%d este mes)", ErrPackageQuotaExceeded, used, limit)
	}
	return nil
}

// CheckDriverQuota verifies tenant is active and within max_drivers.
func (q *QuotaService) CheckDriverQuota(ctx context.Context, tenantID uint) error {
	if q == nil || q.db == nil || tenantID == 0 {
		return nil
	}
	var limit int
	var active bool
	if err := q.db.QueryRowContext(ctx, `
		SELECT max_drivers, COALESCE(is_active, false)
		FROM tenants WHERE id = $1
	`, tenantID).Scan(&limit, &active); err != nil {
		return err
	}
	if !active {
		return ErrTenantSuspended
	}
	if limit <= 0 {
		return nil
	}
	var used int
	if err := q.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM drivers WHERE tenant_id = $1 AND is_active = true
	`, tenantID).Scan(&used); err != nil {
		return err
	}
	if used >= limit {
		return fmt.Errorf("%w (%d/%d activos)", ErrDriverQuotaExceeded, used, limit)
	}
	return nil
}

// CheckStorageQuota verifies uploadBytes fits within storage_limit_mb.
func (q *QuotaService) CheckStorageQuota(ctx context.Context, tenantID uint, uploadBytes int64) error {
	if q == nil || q.db == nil || tenantID == 0 {
		return nil
	}
	var limitMB int64
	if err := q.db.QueryRowContext(ctx, `SELECT COALESCE(storage_limit_mb, 10240) FROM tenants WHERE id = $1`, tenantID).Scan(&limitMB); err != nil {
		return err
	}
	if limitMB <= 0 {
		return nil
	}
	var usedBytes int64
	_ = q.db.QueryRowContext(ctx, `SELECT COALESCE(used_bytes, 0) FROM tenant_storage_usage WHERE tenant_id = $1`, tenantID).Scan(&usedBytes)
	if usedBytes+uploadBytes > limitMB*1024*1024 {
		return fmt.Errorf("%w (%d MB disponibles)", ErrStorageQuotaExceeded, limitMB)
	}
	return nil
}

// RecordStorageUsage increments tracked byte usage for a tenant.
func (q *QuotaService) RecordStorageUsage(ctx context.Context, tenantID uint, addBytes int64) {
	if q == nil || q.db == nil || tenantID == 0 || addBytes <= 0 {
		return
	}
	_, _ = q.db.ExecContext(ctx, `
		INSERT INTO tenant_storage_usage (tenant_id, used_bytes, file_count, updated_at)
		VALUES ($1, $2, 1, CURRENT_TIMESTAMP)
		ON CONFLICT (tenant_id) DO UPDATE SET
			used_bytes = tenant_storage_usage.used_bytes + EXCLUDED.used_bytes,
			file_count = tenant_storage_usage.file_count + 1,
			updated_at = CURRENT_TIMESTAMP
	`, tenantID, addBytes)
}

// HasFeature checks a feature flag on tenants.features JSONB.
func (q *QuotaService) HasFeature(ctx context.Context, tenantID uint, feature string) bool {
	if q == nil || q.db == nil || tenantID == 0 {
		return true
	}
	var raw []byte
	if err := q.db.QueryRowContext(ctx, `SELECT COALESCE(features, '{}'::jsonb) FROM tenants WHERE id = $1`, tenantID).Scan(&raw); err != nil {
		return false
	}
	var flags map[string]bool
	if err := json.Unmarshal(raw, &flags); err != nil {
		return true
	}
	val, exists := flags[feature]
	if !exists {
		return true
	}
	return val
}

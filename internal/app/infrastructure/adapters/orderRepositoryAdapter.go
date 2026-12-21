package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/tenantctx"

	"github.com/lib/pq"
)

type OrderRepositoryPostgres struct {
	db *sql.DB
}

func NewOrderRepositoryPostgres(db *sql.DB) *OrderRepositoryPostgres {
	return &OrderRepositoryPostgres{db: db}
}

func (r *OrderRepositoryPostgres) Create(ctx context.Context, tx *sql.Tx, order *entities.Order) error {
	tenantID := order.TenantID
	if tenantID == 0 {
		if scope, ok := tenantctx.FromContext(ctx); ok {
			tid, err := scope.WriteTenantID()
			if err != nil {
				return err
			}
			tenantID = tid
		}
	}
	if tenantID == 0 {
		return tenantctx.ErrMissingTenantContext
	}
	order.TenantID = tenantID

	query := `
		INSERT INTO orders (
			tenant_id,
			create_at,
			assigned_at,
			observation,
			status,
			typeservice,
			iddriver,
			idvehicle
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`

	args := []interface{}{
		tenantID,
		order.CreateAt,
		order.AssignedAt,
		order.Observation,
		order.Status,
		order.TypeService,
		order.DriverID,
		order.VehicleID,
	}

	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, query, args...).Scan(&order.ID)
	} else {
		err = r.db.QueryRowContext(ctx, query, args...).Scan(&order.ID)
	}

	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("order create canceled: %w", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("order create timeout: %w", err)
		}
		log.Printf("ERROR creating order: %v", err)
		return fmt.Errorf("order create: %w", err)
	}

	log.Printf("✓ Order created successfully: ID=%d, TenantID=%d, Status=%s", order.ID, tenantID, order.Status)
	return nil
}

func (r *OrderRepositoryPostgres) Update(ctx context.Context, order *entities.Order) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		UPDATE orders
		SET assigned_at = $1, observation = $2, status = $3, typeservice = $4, iddriver = $5, idvehicle = $6
		WHERE id = $7
		  AND ($8::boolean = false OR $9::boolean = true OR tenant_id = $10)
	`

	result, err := r.db.ExecContext(ctx, query,
		order.AssignedAt,
		order.Observation,
		order.Status,
		order.TypeService,
		order.DriverID,
		order.VehicleID,
		order.ID,
		hasScope, isGlobal, tid,
	)
	if err != nil {
		log.Printf("ERROR updating order %d: %v", order.ID, err)
		return fmt.Errorf("update order: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return repository.ErrOrderNotFound
	}
	return nil
}

func (r *OrderRepositoryPostgres) UpdateStatus(ctx context.Context, id uint, status string, observation *string) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		UPDATE orders
		SET status = $1, observation = $2
		WHERE id = $3
		  AND ($4::boolean = false OR $5::boolean = true OR tenant_id = $6)
	`

	result, err := r.db.ExecContext(ctx, query, status, observation, id, hasScope, isGlobal, tid)
	if err != nil {
		log.Printf("ERROR updating order status %d: %v", id, err)
		return fmt.Errorf("update order status: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return repository.ErrOrderNotFound
	}
	return nil
}

func (r *OrderRepositoryPostgres) AssignDriverAndVehicle(ctx context.Context, id uint, driverID, vehicleID uint) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		UPDATE orders
		SET iddriver = $1, idvehicle = $2, assigned_at = CURRENT_TIMESTAMP, status = $3
		WHERE id = $4
		  AND ($5::boolean = false OR $6::boolean = true OR tenant_id = $7)
	`

	result, err := r.db.ExecContext(ctx, query, driverID, vehicleID, "asignada", id, hasScope, isGlobal, tid)
	if err != nil {
		log.Printf("ERROR assigning driver/vehicle to order %d: %v", id, err)
		return fmt.Errorf("assign driver and vehicle: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return repository.ErrOrderNotFound
	}
	return nil
}

func (r *OrderRepositoryPostgres) Delete(ctx context.Context, id uint) error {
	return r.DeleteWithTx(ctx, nil, id)
}

func (r *OrderRepositoryPostgres) DeleteWithTx(ctx context.Context, tx *sql.Tx, id uint) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `DELETE FROM orders WHERE id = $1 AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)`

	var result sql.Result
	var err error
	if tx != nil {
		result, err = tx.ExecContext(ctx, query, id, hasScope, isGlobal, tid)
	} else {
		result, err = r.db.ExecContext(ctx, query, id, hasScope, isGlobal, tid)
	}
	if err != nil {
		log.Printf("ERROR deleting order %d: %v", id, err)
		return fmt.Errorf("delete order: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return repository.ErrOrderNotFound
	}
	return nil
}

func (r *OrderRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Order, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT
			o.id,
			o.tenant_id,
			o.create_at,
			o.assigned_at,
			o.observation,
			o.status,
			o.typeservice,
			o.iddriver,
			o.idvehicle,
			COALESCE(array_agg(p.id) FILTER (WHERE p.id IS NOT NULL), '{}') as package_ids
		FROM orders o
		LEFT JOIN packages p ON o.id = p.idorder
		WHERE o.id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR o.tenant_id = $4)
		GROUP BY o.id, o.tenant_id, o.create_at, o.assigned_at, o.observation, o.status, o.typeservice, o.iddriver, o.idvehicle
	`

	var order entities.Order
	var packageIDs []int64

	err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(
		&order.ID,
		&order.TenantID,
		&order.CreateAt,
		&order.AssignedAt,
		&order.Observation,
		&order.Status,
		&order.TypeService,
		&order.DriverID,
		&order.VehicleID,
		(*pq.Int64Array)(&packageIDs),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, repository.ErrOrderNotFound
		}
		return nil, fmt.Errorf("get order by id: %w", err)
	}

	order.PackageIDs = make([]uint, len(packageIDs))
	for i, pid := range packageIDs {
		order.PackageIDs[i] = uint(pid)
	}

	return &order, nil
}

func (r *OrderRepositoryPostgres) List(ctx context.Context, orderID uint, limit, offset int, typeService, status string) ([]*entities.Order, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, create_at, assigned_at, observation, status, typeservice, iddriver, idvehicle
		FROM orders
		WHERE 1=1
	`
	args := []interface{}{}
	argPosition := 1

	if hasScope && !isGlobal {
		query += fmt.Sprintf(" AND tenant_id = $%d", argPosition)
		args = append(args, tid)
		argPosition++
	}
	if typeService != "" {
		query += fmt.Sprintf(" AND typeservice = $%d", argPosition)
		args = append(args, typeService)
		argPosition++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argPosition)
		args = append(args, status)
		argPosition++
	}
	if orderID != 0 {
		query += fmt.Sprintf(" AND id = $%d", argPosition)
		args = append(args, orderID)
		argPosition++
	}

	query += fmt.Sprintf(" ORDER BY create_at DESC LIMIT $%d OFFSET $%d", argPosition, argPosition+1)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	defer rows.Close()

	var orders []*entities.Order
	for rows.Next() {
		var order entities.Order
		if err := rows.Scan(
			&order.ID,
			&order.TenantID,
			&order.CreateAt,
			&order.AssignedAt,
			&order.Observation,
			&order.Status,
			&order.TypeService,
			&order.DriverID,
			&order.VehicleID,
		); err != nil {
			return nil, fmt.Errorf("scan order: %w", err)
		}
		orders = append(orders, &order)
	}
	return orders, rows.Err()
}

func (r *OrderRepositoryPostgres) ListByDriver(ctx context.Context, driverID uint, limit, offset int) ([]*entities.Order, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, create_at, assigned_at, observation, status, typeservice, iddriver, idvehicle
		FROM orders
		WHERE iddriver = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
		ORDER BY create_at DESC
		LIMIT $5 OFFSET $6
	`

	rows, err := r.db.QueryContext(ctx, query, driverID, hasScope, isGlobal, tid, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list orders by driver: %w", err)
	}
	defer rows.Close()

	var orders []*entities.Order
	for rows.Next() {
		var order entities.Order
		if err := rows.Scan(
			&order.ID,
			&order.TenantID,
			&order.CreateAt,
			&order.AssignedAt,
			&order.Observation,
			&order.Status,
			&order.TypeService,
			&order.DriverID,
			&order.VehicleID,
		); err != nil {
			return nil, fmt.Errorf("scan order: %w", err)
		}
		orders = append(orders, &order)
	}
	return orders, rows.Err()
}

func (r *OrderRepositoryPostgres) Count(ctx context.Context, typeService, status string) (int64, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT COUNT(*) FROM orders
		WHERE typeservice ILIKE $1 AND status ILIKE $2
		  AND ($3::boolean = false OR $4::boolean = true OR tenant_id = $5)
	`
	var count int64
	if err := r.db.QueryRowContext(ctx, query, "%"+typeService+"%", "%"+status+"%", hasScope, isGlobal, tid).Scan(&count); err != nil {
		return 0, fmt.Errorf("count orders: %w", err)
	}
	return count, nil
}

func (r *OrderRepositoryPostgres) CountByDriver(ctx context.Context, driverID uint) (int64, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT COUNT(*) FROM orders
		WHERE iddriver = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`
	var count int64
	if err := r.db.QueryRowContext(ctx, query, driverID, hasScope, isGlobal, tid).Scan(&count); err != nil {
		return 0, fmt.Errorf("count orders by driver: %w", err)
	}
	return count, nil
}

func (r *OrderRepositoryPostgres) ListOrderUnassigned(ctx context.Context, limit, offset int, id uint) ([]*entities.Order, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, status, typeservice
		FROM orders
		WHERE status = 'pendiente'
	`
	args := []interface{}{}
	argPosition := 1

	if hasScope && !isGlobal {
		query += fmt.Sprintf(" AND tenant_id = $%d", argPosition)
		args = append(args, tid)
		argPosition++
	}
	if id != 0 {
		query += fmt.Sprintf(" AND id = $%d", argPosition)
		args = append(args, id)
		argPosition++
	}

	query += fmt.Sprintf(" ORDER BY create_at DESC LIMIT $%d OFFSET $%d", argPosition, argPosition+1)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list orders unassigned: %w", err)
	}
	defer rows.Close()

	var orders []*entities.Order
	for rows.Next() {
		var order entities.Order
		if err := rows.Scan(&order.ID, &order.TenantID, &order.Status, &order.TypeService); err != nil {
			return nil, fmt.Errorf("scan order: %w", err)
		}
		orders = append(orders, &order)
	}
	return orders, rows.Err()
}

func (r *OrderRepositoryPostgres) CountOrdersUnassigned(ctx context.Context) (int64, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT COUNT(*) FROM orders
		WHERE status = 'pendiente'
		  AND ($1::boolean = false OR $2::boolean = true OR tenant_id = $3)
	`
	var count int64
	if err := r.db.QueryRowContext(ctx, query, hasScope, isGlobal, tid).Scan(&count); err != nil {
		return 0, fmt.Errorf("count orders: %w", err)
	}
	return count, nil
}

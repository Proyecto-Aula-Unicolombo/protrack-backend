package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/app/domain/tenantctx"
)

type AssignOrderInput struct {
	OrderID   uint
	DriverID  uint
	VehicleID uint
}

var (
	ErrOrderCannotBeReassigned = errors.New("una orden entregada o cancelada no puede ser reasignada")
	ErrOrderNotFound           = errors.New("order not found")
)

type AssignOrderUseCase struct {
	orderRepo   repository.OrderRepository
	driverRepo  repository.DriverRepository
	vehicleRepo repository.VehicleRepository
	txProvider  repository.TxProvider
}

func NewAssignOrderUseCase(
	orderRepo repository.OrderRepository,
	driverRepo repository.DriverRepository,
	vehicleRepo repository.VehicleRepository,
	txProvider repository.TxProvider,
) *AssignOrderUseCase {
	return &AssignOrderUseCase{
		orderRepo:   orderRepo,
		driverRepo:  driverRepo,
		vehicleRepo: vehicleRepo,
		txProvider:  txProvider,
	}
}

// Execute performs a true ACID transactional assignment / reassignment (RN-20, RN-21, RN-22).
func (uc *AssignOrderUseCase) Execute(ctx context.Context, input AssignOrderInput) error {
	if input.OrderID == 0 || input.DriverID == 0 || input.VehicleID == 0 {
		return ErrInvalidOrderInput
	}

	tx, err := uc.txProvider.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = uc.txProvider.RollbackTx(ctx, tx)
		}
	}()

	// Lock order row and enforce tenant isolation
	var currentStatus string
	var orderTenantID uint
	if err := tx.QueryRowContext(ctx, `SELECT status, tenant_id FROM orders WHERE id = $1 FOR UPDATE`, input.OrderID).Scan(&currentStatus, &orderTenantID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOrderNotFound
		}
		return fmt.Errorf("lock order: %w", err)
	}
	if scope, ok := tenantctx.FromContext(ctx); ok && !scope.CanAccessTenant(orderTenantID) {
		return ErrOrderNotFound
	}
	if states.IsOrderTerminal(currentStatus) {
		return ErrOrderCannotBeReassigned
	}

	// Lock and validate driver availability in same tenant (RN-21)
	var driverActive bool
	if err := tx.QueryRowContext(ctx, `SELECT is_active FROM drivers WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, input.DriverID, orderTenantID).Scan(&driverActive); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDriverNotFound
		}
		return fmt.Errorf("lock driver: %w", err)
	}
	if !driverActive {
		return ErrDriverUnavailable
	}
	var driverBusy int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM orders
		WHERE iddriver = $1 AND tenant_id = $2 AND id <> $3 AND status IN ('asignada', 'en camino')
	`, input.DriverID, orderTenantID, input.OrderID).Scan(&driverBusy); err != nil {
		return fmt.Errorf("check driver busy: %w", err)
	}
	if driverBusy > 0 {
		return ErrDriverUnavailable
	}

	// Lock and validate vehicle availability in same tenant (RN-21)
	var vehicleActive bool
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(is_active, true) FROM vehicles WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, input.VehicleID, orderTenantID).Scan(&vehicleActive); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVehicleNotFound
		}
		return fmt.Errorf("lock vehicle: %w", err)
	}
	if !vehicleActive {
		return ErrVehicleUnavailable
	}
	var vehicleBusy int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM orders
		WHERE idvehicle = $1 AND tenant_id = $2 AND id <> $3 AND status IN ('asignada', 'en camino')
	`, input.VehicleID, orderTenantID, input.OrderID).Scan(&vehicleBusy); err != nil {
		return fmt.Errorf("check vehicle busy: %w", err)
	}
	if vehicleBusy > 0 {
		return ErrVehicleUnavailable
	}

	nextStatus := currentStatus
	if currentStatus == states.OrderPending || currentStatus == states.OrderIncident {
		nextStatus = states.OrderAssigned
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE orders
		SET iddriver = $1, idvehicle = $2, status = $3, assigned_at = COALESCE(assigned_at, CURRENT_TIMESTAMP)
		WHERE id = $4 AND tenant_id = $5
	`, input.DriverID, input.VehicleID, nextStatus, input.OrderID, orderTenantID); err != nil {
		return fmt.Errorf("update order assignment: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE packages
		SET status = 'asignado', updated_at = CURRENT_TIMESTAMP
		WHERE idorder = $1 AND tenant_id = $2 AND status = 'pendiente'
	`, input.OrderID, orderTenantID); err != nil {
		return fmt.Errorf("update packages status: %w", err)
	}

	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

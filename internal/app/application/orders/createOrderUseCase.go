package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/app/domain/tenantctx"

	"github.com/lib/pq"
)

type CreateOrderInput struct {
	TenantID    uint
	Observation *string
	DriverID    *uint
	VehicleID   *uint
	PackageIDs  []uint
	TypeService string
}

type CreateOrderOutput struct {
	ID       uint
	Status   string
	CreateAt time.Time
}

var (
	ErrInvalidOrderInput   = errors.New("invalid order input")
	ErrDriverNotFound      = errors.New("driver not found")
	ErrVehicleNotFound     = errors.New("vehicle not found")
	ErrDriverUnavailable   = errors.New("el conductor ya tiene una orden activa o está inactivo")
	ErrVehicleUnavailable  = errors.New("el vehículo ya está asignado a una orden activa o está inactivo")
	ErrNoPackagesProvided  = errors.New("no packages provided for order")
	ErrPackageNotAvailable = errors.New("uno o más paquetes no están en estado pendiente o ya pertenecen a otra orden")
)

type CreateOrderUseCase struct {
	orderRepo   repository.OrderRepository
	driverRepo  repository.DriverRepository
	vehicleRepo repository.VehicleRepository
	packageRepo repository.PackageRepository
	txProvider  repository.TxProvider
}

func NewCreateOrderUseCase(
	orderRepo repository.OrderRepository,
	driverRepo repository.DriverRepository,
	vehicleRepo repository.VehicleRepository,
	packageRepo repository.PackageRepository,
	txProvider repository.TxProvider,
) *CreateOrderUseCase {
	return &CreateOrderUseCase{
		orderRepo:   orderRepo,
		driverRepo:  driverRepo,
		vehicleRepo: vehicleRepo,
		packageRepo: packageRepo,
		txProvider:  txProvider,
	}
}

func (uc *CreateOrderUseCase) Execute(ctx context.Context, input CreateOrderInput) (*CreateOrderOutput, error) {
	if len(input.PackageIDs) == 0 {
		return nil, ErrNoPackagesProvided
	}
	normalizedService, ok := states.NormalizeServiceType(input.TypeService)
	if !ok {
		return nil, fmt.Errorf("%w: tipo de servicio inválido (Estándar, Express, Premium)", ErrInvalidOrderInput)
	}

	// RN-18: Deduplicar paquetes
	seen := make(map[uint]struct{}, len(input.PackageIDs))
	uniquePkgIDs := make([]uint, 0, len(input.PackageIDs))
	for _, id := range input.PackageIDs {
		if id == 0 {
			continue
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			uniquePkgIDs = append(uniquePkgIDs, id)
		}
	}
	if len(uniquePkgIDs) == 0 {
		return nil, ErrNoPackagesProvided
	}

	tx, err := uc.txProvider.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = uc.txProvider.RollbackTx(ctx, tx)
		}
	}()

	orderTenantID := input.TenantID
	if orderTenantID == 0 {
		if scope, ok := tenantctx.FromContext(ctx); ok {
			tid, err := scope.WriteTenantID()
			if err != nil {
				return nil, err
			}
			orderTenantID = tid
		}
	}
	if orderTenantID == 0 {
		return nil, tenantctx.ErrMissingTenantContext
	}

	// RN-21 + Multi-Tenant: Validar existencia, mismo tenant y disponibilidad de conductor
	if input.DriverID != nil && *input.DriverID > 0 {
		var isActive bool
		if err := tx.QueryRowContext(ctx, `SELECT is_active FROM drivers WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, *input.DriverID, orderTenantID).Scan(&isActive); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrDriverNotFound
			}
			return nil, fmt.Errorf("check driver: %w", err)
		}
		if !isActive {
			return nil, ErrDriverUnavailable
		}
		var busyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE iddriver = $1 AND tenant_id = $2 AND status IN ('asignada', 'en camino')`, *input.DriverID, orderTenantID).Scan(&busyCount); err != nil {
			return nil, fmt.Errorf("check driver active orders: %w", err)
		}
		if busyCount > 0 {
			return nil, ErrDriverUnavailable
		}
	}

	// RN-21 + Multi-Tenant: Validar existencia, mismo tenant y disponibilidad de vehículo
	if input.VehicleID != nil && *input.VehicleID > 0 {
		var isActive bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(is_active, true) FROM vehicles WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, *input.VehicleID, orderTenantID).Scan(&isActive); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrVehicleNotFound
			}
			return nil, fmt.Errorf("check vehicle: %w", err)
		}
		if !isActive {
			return nil, ErrVehicleUnavailable
		}
		var busyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE idvehicle = $1 AND tenant_id = $2 AND status IN ('asignada', 'en camino')`, *input.VehicleID, orderTenantID).Scan(&busyCount); err != nil {
			return nil, fmt.Errorf("check vehicle active orders: %w", err)
		}
		if busyCount > 0 {
			return nil, ErrVehicleUnavailable
		}
	}

	// RN-17, RN-18 + Multi-Tenant: Bloquear y validar que todos los paquetes sean del mismo tenant y estén 'pendiente'
	rows, err := tx.QueryContext(ctx, `
		SELECT id, status, idorder
		FROM packages
		WHERE id = ANY($1) AND tenant_id = $2
		FOR UPDATE
	`, pq.Array(uniquePkgIDs), orderTenantID)
	if err != nil {
		return nil, fmt.Errorf("lock packages: %w", err)
	}
	foundCount := 0
	for rows.Next() {
		var pid uint
		var pstatus string
		var oid sql.NullInt64
		if err := rows.Scan(&pid, &pstatus, &oid); err != nil {
			_ = rows.Close()
			return nil, err
		}
		foundCount++
		if pstatus != states.PackagePending || oid.Valid {
			_ = rows.Close()
			return nil, ErrPackageNotAvailable
		}
	}
	_ = rows.Close()
	if foundCount != len(uniquePkgIDs) {
		return nil, ErrPackageNotAvailable
	}

	// RN-19: Estado inicial automático
	now := time.Now()
	var assignedAt *time.Time
	status := states.OrderPending
	if input.DriverID != nil && *input.DriverID > 0 && input.VehicleID != nil && *input.VehicleID > 0 {
		status = states.OrderAssigned
		assignedAt = &now
	}

	order := &entities.Order{
		TenantID:    orderTenantID,
		CreateAt:    now,
		AssignedAt:  assignedAt,
		Observation: input.Observation,
		Status:      status,
		TypeService: normalizedService,
		DriverID:    input.DriverID,
		VehicleID:   input.VehicleID,
	}

	if err := uc.orderRepo.Create(ctx, tx, order); err != nil {
		return nil, fmt.Errorf("create order: %w", err)
	}

	// Asociar paquetes y pasarlos a estado 'asignado' atómicamente
	if _, err := tx.ExecContext(ctx, `
		UPDATE packages
		SET idorder = $1, status = 'asignado', updated_at = CURRENT_TIMESTAMP
		WHERE id = ANY($2) AND tenant_id = $3
	`, order.ID, pq.Array(uniquePkgIDs), orderTenantID); err != nil {
		return nil, fmt.Errorf("assign packages to order: %w", err)
	}

	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	committed = true

	return &CreateOrderOutput{
		ID:       order.ID,
		Status:   order.Status,
		CreateAt: order.CreateAt,
	}, nil
}

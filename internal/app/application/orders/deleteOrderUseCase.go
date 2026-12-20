package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"protrack-backend/internal/app/domain/ports/repository"
)

var (
	ErrCannotDeleteOrder = errors.New("solo se pueden eliminar órdenes en estado pendiente")
)

type DeleteOrderUseCase struct {
	orderRepo   repository.OrderRepository
	packageRepo repository.PackageRepository
	txProvider  repository.TxProvider
}

func NewDeleteOrderUseCase(
	orderRepo repository.OrderRepository,
	packageRepo repository.PackageRepository,
	txProvider repository.TxProvider,
) *DeleteOrderUseCase {
	return &DeleteOrderUseCase{
		orderRepo:   orderRepo,
		packageRepo: packageRepo,
		txProvider:  txProvider,
	}
}

func (uc *DeleteOrderUseCase) Execute(ctx context.Context, id uint) error {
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

	var currentStatus string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM orders WHERE id = $1 FOR UPDATE`, id).Scan(&currentStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOrderNotFound
		}
		return fmt.Errorf("lock order: %w", err)
	}

	if currentStatus != "pendiente" {
		return ErrCannotDeleteOrder
	}

	// RN-23: Desasociar paquetes y restaurarlos a 'pendiente'
	if err := uc.packageRepo.UnassignPackagesFromOrder(ctx, tx, id); err != nil {
		return fmt.Errorf("unassign packages from order: %w", err)
	}

	if err := uc.orderRepo.DeleteWithTx(ctx, tx, id); err != nil {
		return fmt.Errorf("delete order: %w", err)
	}

	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

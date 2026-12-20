package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/states"
)

type UpdateOrderStatusInput struct {
	OrderID     uint
	Status      string
	Observation *string
}

var (
	ErrInvalidStatus     = errors.New("estado de orden inválido")
	ErrInvalidTransition = errors.New("transición de estado no permitida para esta orden")
)

type UpdateOrderStatusUseCase struct {
	orderRepo repository.OrderRepository
	db        *sql.DB
}

func NewUpdateOrderStatusUseCase(orderRepo repository.OrderRepository, db ...*sql.DB) *UpdateOrderStatusUseCase {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &UpdateOrderStatusUseCase{orderRepo: orderRepo, db: conn}
}

func (uc *UpdateOrderStatusUseCase) Execute(ctx context.Context, input UpdateOrderStatusInput) error {
	if !states.IsValidOrderStatus(input.Status) {
		return ErrInvalidStatus
	}

	order, err := uc.orderRepo.GetByID(ctx, input.OrderID)
	if err != nil {
		return fmt.Errorf("get order: %w", err)
	}
	if order == nil {
		return ErrOrderNotFound
	}

	if !states.CanTransitionOrder(order.Status, input.Status) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, order.Status, input.Status)
	}

	if uc.db == nil {
		obs := input.Observation
		if obs == nil {
			obs = order.Observation
		}
		return uc.orderRepo.UpdateStatus(ctx, input.OrderID, input.Status, obs)
	}

	tx, err := uc.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		UPDATE orders
		SET status = $1::text,
		    observation = COALESCE($2::text, observation),
		    started_at = CASE WHEN $1::text = 'en camino' AND started_at IS NULL THEN CURRENT_TIMESTAMP ELSE started_at END,
		    completed_at = CASE WHEN $1::text IN ('entregado', 'cancelado') THEN CURRENT_TIMESTAMP ELSE completed_at END
		WHERE id = $3
	`, input.Status, input.Observation, input.OrderID)
	if err != nil {
		return fmt.Errorf("update order status: %w", err)
	}

	// Synchronize package states cleanly on route start or cancellation
	if input.Status == states.OrderInTransit {
		_, err = tx.ExecContext(ctx, `
			UPDATE packages
			SET status = 'en camino', updated_at = CURRENT_TIMESTAMP
			WHERE idorder = $1 AND status IN ('pendiente', 'asignado')
		`, input.OrderID)
		if err != nil {
			return fmt.Errorf("sync packages to en camino: %w", err)
		}
	} else if input.Status == states.OrderCancelled {
		_, err = tx.ExecContext(ctx, `
			UPDATE packages
			SET status = 'cancelado', updated_at = CURRENT_TIMESTAMP
			WHERE idorder = $1 AND status <> 'entregado'
		`, input.OrderID)
		if err != nil {
			return fmt.Errorf("sync packages to cancelado: %w", err)
		}
	}

	return tx.Commit()
}

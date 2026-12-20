package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"protrack-backend/internal/app/domain/ports/repository"
)

var (
	ErrUserNotFoundDelete  = errors.New("Usuario no encontrado")
	ErrUserHasActiveOrders = errors.New("El usuario tiene órdenes activas y no puede ser eliminado")
)

type DeleteUserUseCase struct {
	repo       repository.UserRepository
	driverRepo repository.DriverRepository
	txProvider repository.TxProvider
	db         *sql.DB
}

func NewDeleteUserUseCase(repo repository.UserRepository, driverRepo repository.DriverRepository, txProvider repository.TxProvider, db ...*sql.DB) *DeleteUserUseCase {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &DeleteUserUseCase{repo: repo, driverRepo: driverRepo, txProvider: txProvider, db: conn}
}

func (uc *DeleteUserUseCase) Execute(ctx context.Context, id uint) error {
	if id == 0 {
		return ErrInvalidID
	}

	user, err := uc.repo.GetUserByID(id)
	if err != nil {
		return ErrUserNotFound
	}

	// RN-02: No eliminar conductores con órdenes activas o historial activo
	if user.Role == "driver" && uc.db != nil {
		var hasActive bool
		err := uc.db.QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM orders o
				JOIN drivers d ON d.id = o.iddriver
				WHERE d.iduser = $1 AND o.status IN ('pendiente', 'asignada', 'en camino', 'incidente')
			)
		`, id).Scan(&hasActive)
		if err == nil && hasActive {
			return ErrUserHasActiveOrders
		}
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

	if user.Role == "driver" {
		if err := uc.driverRepo.DeleteDriverByUserIDTx(tx, id); err != nil {
			return fmt.Errorf("delete driver: %w", err)
		}
	}
	if err := uc.repo.DeleteUser(tx, id); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

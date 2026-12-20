package usepackages

import (
	"context"
	"errors"
	"fmt"
	"log"
	"protrack-backend/internal/app/domain/ports/repository"
)

var (
	ErrToGetPackage = errors.New("error to get package")
	ErrToGetStatus  = errors.New("error to get package status")
	ErrCannotCancel = errors.New("package cannot be cancelled")
)

type CancelPackageUseCase struct {
	PackageRepo       repository.PackageRepository
	ComertialInfoRepo repository.ComercialInformationRepository
	ProviderTx        repository.TxProvider
}

func NewCancellPackageUseCase(
	packageRepo repository.PackageRepository,
	comertialInfoRepo repository.ComercialInformationRepository,
	providerTx repository.TxProvider,
) *CancelPackageUseCase {
	return &CancelPackageUseCase{
		PackageRepo:       packageRepo,
		ComertialInfoRepo: comertialInfoRepo,
		ProviderTx:        providerTx,
	}
}

func (u *CancelPackageUseCase) Execute(ctx context.Context, numPackage string) error {
	return u.ExecuteForSender(ctx, numPackage, 0)
}

func (u *CancelPackageUseCase) ExecuteForSender(ctx context.Context, numPackage string, senderID uint) error {
	pkg, err := u.PackageRepo.GetByNumPackage(ctx, numPackage)
	if err != nil {
		log.Printf("ERROR: Failed to get package by numpackage %s: %v", numPackage, err)
		return ErrToGetPackage
	}

	// Prevent cross-tenant IDOR: B2B senders may only cancel their own packages (RN-05)
	if senderID > 0 && pkg.SenderID != senderID {
		return ErrAccessDenied
	}

	tx, err := u.ProviderTx.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = u.ProviderTx.RollbackTx(ctx, tx)
		}
	}()

	// Re-verify status atomically inside transaction with row lock (RN-13)
	var currentStatus string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM packages WHERE id = $1 FOR UPDATE`, pkg.ID).Scan(&currentStatus); err != nil {
		return ErrToGetStatus
	}
	if currentStatus != "pendiente" {
		return ErrCannotCancel
	}

	// RN-14: Cancelación irreversible y reversión comercial atómica
	if err := u.PackageRepo.DeletePackage(ctx, tx, pkg.ID); err != nil {
		return fmt.Errorf("delete package: %w", err)
	}
	if err := u.ComertialInfoRepo.Delete(ctx, tx, pkg.ComercialInformationID); err != nil {
		return fmt.Errorf("delete comercial information: %w", err)
	}

	if err := u.ProviderTx.CommitTx(ctx, tx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true

	return nil
}

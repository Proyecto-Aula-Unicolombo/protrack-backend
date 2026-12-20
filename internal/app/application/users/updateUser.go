package users

import (
	"context"
	"errors"
	"fmt"
	"protrack-backend/internal/app/application/users/drivers"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/states"
	"protrack-backend/internal/utils"
)

type UpdateUserUseCase struct {
	repo       repository.UserRepository
	driverRepo repository.DriverRepository
	txProvider repository.TxProvider
}

func NewUpdateUserUseCase(repo repository.UserRepository, driverRepo repository.DriverRepository, txProvider repository.TxProvider) *UpdateUserUseCase {
	return &UpdateUserUseCase{repo: repo, driverRepo: driverRepo, txProvider: txProvider}
}

type UpdateUserInput struct {
	ID       uint
	Name     string
	LastName string
	Email    string
	Password string
	Role     string
	Driver   drivers.DriverUpdateDTO
}

func (uc *UpdateUserUseCase) Execute(ctx context.Context, input UpdateUserInput) error {
	if input.ID == 0 {
		return ErrInvalidID
	}

	existingUser, err := uc.repo.GetUserByID(input.ID)
	if err != nil {
		return ErrUserNotFound
	}

	if input.Password != "" && len(input.Password) < 8 {
		return ErrPasswordTooShort
	}
	if input.Role != "" && !states.IsValidRole(input.Role) {
		return ErrInvalidRole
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

	if existingUser.Role == "driver" && (input.Driver.PhoneNumber != "" || input.Driver.LicenseNo != "") {
		driver, err := uc.driverRepo.GetDriverByUserID(input.ID)
		if err != nil {
			return errors.New("conductor no encontrado")
		}
		if input.Driver.PhoneNumber != "" {
			driver.PhoneNumber = input.Driver.PhoneNumber
		}
		if input.Driver.LicenseNo != "" {
			driver.LicenseNo = input.Driver.LicenseNo
		}
		driver.UserID = input.ID
		if err := uc.driverRepo.UpdateDriverTx(tx, driver); err != nil {
			return fmt.Errorf("error updating driver: %w", err)
		}
	}

	if input.Name != "" {
		existingUser.Name = input.Name
	}
	if input.LastName != "" {
		existingUser.LastName = input.LastName
	}
	if input.Email != "" {
		existingUser.Email = input.Email
	}
	if input.Password != "" {
		hashedPassword, err := utils.HashPassword(input.Password)
		if err != nil {
			return fmt.Errorf("error hashing password: %w", err)
		}
		existingUser.Password = hashedPassword
	} else {
		// Leave empty so repository preserves the stored password hash
		existingUser.Password = ""
	}
	if input.Role != "" {
		existingUser.Role = input.Role
	}

	if err := uc.repo.UpdateUser(tx, existingUser); err != nil {
		return fmt.Errorf("error updating user: %w", err)
	}

	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true

	return nil
}

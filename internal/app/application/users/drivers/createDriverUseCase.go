package drivers

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/domain/tenantctx"
	"protrack-backend/internal/utils"
)

type CreateDriverInput struct {
	TenantID   uint
	Name       string
	LastName   string
	Email      string
	Password   string
	Phone      string
	NumLicence string
}

type CreateDriverOutput struct {
	UserID            uint   `json:"user_id"`
	Email             string `json:"email"`
	TemporaryPassword string `json:"temporary_password,omitempty"`
}

type CreateDriverUseCase struct {
	userRepo   repository.UserRepository
	driver     repository.DriverRepository
	txProvider repository.TxProvider
}

func NewCreateDriverUseCase(userRepo repository.UserRepository, driver repository.DriverRepository, txProvider repository.TxProvider) *CreateDriverUseCase {
	return &CreateDriverUseCase{
		userRepo:   userRepo,
		driver:     driver,
		txProvider: txProvider,
	}
}

var (
	ErrInvalidInput      = errors.New("invalid input")
	ErrUserAlreadyExists = errors.New("user already exists")
)

func (uc *CreateDriverUseCase) Execute(ctx context.Context, input CreateDriverInput) (*CreateDriverOutput, error) {
	if input.Name == "" || input.LastName == "" || input.Email == "" || input.Phone == "" || input.NumLicence == "" {
		return nil, ErrInvalidInput
	}

	userAlreadyExist, _ := uc.userRepo.GetUserByEmail(input.Email)
	if userAlreadyExist != nil {
		return nil, ErrUserAlreadyExists
	}

	plainPassword := input.Password
	generatedTemp := ""
	if plainPassword == "" {
		var err error
		plainPassword, err = randomString(12)
		if err != nil {
			return nil, err
		}
		generatedTemp = plainPassword
	} else if len(plainPassword) < 8 {
		return nil, fmt.Errorf("%w: la contraseña debe tener al menos 8 caracteres", ErrInvalidInput)
	}

	passwordHashed, err := utils.HashPassword(plainPassword)
	if err != nil {
		return nil, errors.New("error hashing password")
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

	if input.TenantID == 0 {
		return nil, tenantctx.ErrMissingTenantContext
	}
	user := entities.User{
		TenantID: input.TenantID,
		Name:     input.Name,
		LastName: input.LastName,
		Email:    input.Email,
		Password: passwordHashed,
		Role:     "driver",
	}

	if err := uc.userRepo.CreateUserTx(tx, &user); err != nil {
		return nil, err
	}

	driver := entities.Driver{
		TenantID:    input.TenantID,
		UserID:      user.ID,
		PhoneNumber: input.Phone,
		LicenseNo:   input.NumLicence,
		IsActive:    true,
	}
	if err := uc.driver.CreateDriverTx(tx, &driver); err != nil {
		return nil, fmt.Errorf("error creating driver: %w", err)
	}

	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	committed = true

	return &CreateDriverOutput{
		UserID:            user.ID,
		Email:             user.Email,
		TemporaryPassword: generatedTemp,
	}, nil
}

func randomString(length int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%"
	password := make([]byte, length)
	for i := range password {
		num, err := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", err
		}
		password[i] = charset[num.Int64()]
	}
	return string(password), nil
}

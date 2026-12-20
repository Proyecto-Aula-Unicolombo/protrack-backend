package auth

import (
	"database/sql"
	"errors"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/utils"
)

type LoginInput struct {
	Email    string
	Password string
}

type LoginOutput struct {
	Token        string       `json:"token"`
	RefreshToken string       `json:"refresh_token"`
	User         UserResponse `json:"user"`
}

type UserResponse struct {
	ID       uint   `json:"id"`
	TenantID uint   `json:"tenant_id"`
	Name     string `json:"name"`
	LastName string `json:"last_name"`
	Email    string `json:"email"`
	Role     string `json:"role"`
	DriverID *uint  `json:"driver_id,omitempty"`
	SenderID *uint  `json:"sender_id,omitempty"`
}

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrEmptyCredentials   = errors.New("email and password are required")
	ErrInactiveAccount    = errors.New("account is inactive")
)

type LoginUseCase struct {
	userRepo   repository.UserRepository
	driverRepo repository.DriverRepository
	jwtService *auth.JWTService
	db         *sql.DB
}

func NewLoginUseCase(
	userRepo repository.UserRepository,
	driverRepo repository.DriverRepository,
	jwtService *auth.JWTService,
	db ...*sql.DB,
) *LoginUseCase {
	var conn *sql.DB
	if len(db) > 0 {
		conn = db[0]
	}
	return &LoginUseCase{
		userRepo:   userRepo,
		driverRepo: driverRepo,
		jwtService: jwtService,
		db:         conn,
	}
}

func (uc *LoginUseCase) Execute(input LoginInput) (*LoginOutput, error) {
	if input.Email == "" || input.Password == "" {
		return nil, ErrEmptyCredentials
	}

	user, err := uc.userRepo.GetUserByEmail(input.Email)
	if err != nil {
		return nil, ErrInvalidCredentials
	}

	if !utils.VerifyPassword(input.Password, user.Password) {
		return nil, ErrInvalidCredentials
	}

	tenantID := user.TenantID
	if tenantID == 0 {
		tenantID = 1
	}

	var driverID *uint
	if user.Role == "driver" {
		driver, err := uc.driverRepo.GetDriverByUserID(user.ID)
		if err == nil && driver != nil {
			driverID = &driver.ID
		}
	}

	var senderID *uint
	if user.Role == "sender" && uc.db != nil {
		var sid uint
		if err := uc.db.QueryRow(`SELECT id FROM senders WHERE user_id = $1 AND is_active = true LIMIT 1`, user.ID).Scan(&sid); err == nil {
			senderID = &sid
		}
	}

	token, err := uc.jwtService.GenerateTokenWithContext(user.ID, tenantID, user.Email, user.Role, driverID, senderID)
	if err != nil {
		return nil, errors.New("error generating token")
	}

	refreshToken, err := uc.jwtService.GenerateRefreshToken(user.ID, tenantID, user.Email, user.Role, driverID, senderID)
	if err != nil {
		return nil, errors.New("error generating refresh token")
	}

	return &LoginOutput{
		Token:        token,
		RefreshToken: refreshToken,
		User: UserResponse{
			ID:       user.ID,
			TenantID: tenantID,
			Name:     user.Name,
			LastName: user.LastName,
			Email:    user.Email,
			Role:     user.Role,
			DriverID: driverID,
			SenderID: senderID,
		},
	}, nil
}

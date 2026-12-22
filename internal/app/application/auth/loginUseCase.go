package auth

import (
	"database/sql"
	"errors"
	"github.com/google/uuid"
	"protrack-backend/internal/app/domain/ports/repository"
	"protrack-backend/internal/app/infrastructure/security"
	"protrack-backend/internal/externalServices/auth"
	"protrack-backend/internal/utils"
	"strings"
	"time"
)

type LoginInput struct {
	Email      string
	Password   string
	TenantSlug string
}

type TenantSummary struct {
	ID             uint   `json:"id"`
	Name           string `json:"name"`
	Slug           string `json:"slug"`
	Plan           string `json:"plan"`
	LogoURL        string `json:"logo_url,omitempty"`
	PrimaryColor   string `json:"primary_color"`
	SecondaryColor string `json:"secondary_color"`
	Currency       string `json:"currency"`
	Timezone       string `json:"timezone"`
	IsActive       bool   `json:"is_active"`
}

type LoginOutput struct {
	Token        string         `json:"token"`
	RefreshToken string         `json:"refresh_token"`
	User         UserResponse   `json:"user"`
	Tenant       *TenantSummary `json:"tenant,omitempty"`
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
	ErrTenantSuspended    = errors.New("tenant is suspended")
	ErrTenantMismatch     = errors.New("user does not belong to this tenant")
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

	if !user.IsActive {
		return nil, ErrInactiveAccount
	}

	if user.TenantID == 0 {
		return nil, ErrTenantSuspended
	}

	var tenantSummary *TenantSummary
	if uc.db != nil {
		var ts TenantSummary
		var logo sql.NullString
		err := uc.db.QueryRow(`
			SELECT id, name, slug, plan, logo_url, COALESCE(primary_color, '#0B5FFF'), COALESCE(secondary_color, '#0F172A'),
			       COALESCE(currency, 'COP'), COALESCE(timezone, 'America/Bogota'), COALESCE(is_active, false)
			FROM tenants WHERE id = $1
		`, user.TenantID).Scan(&ts.ID, &ts.Name, &ts.Slug, &ts.Plan, &logo, &ts.PrimaryColor, &ts.SecondaryColor, &ts.Currency, &ts.Timezone, &ts.IsActive)
		if err != nil {
			return nil, ErrTenantSuspended
		}
		ts.LogoURL = logo.String
		if !ts.IsActive && user.Role != "superadmin" {
			return nil, ErrTenantSuspended
		}
		if slug := strings.TrimSpace(input.TenantSlug); slug != "" && user.Role != "superadmin" {
			if !strings.EqualFold(ts.Slug, slug) {
				return nil, ErrTenantMismatch
			}
		}
		tenantSummary = &ts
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
		if err := uc.db.QueryRow(`SELECT id FROM senders WHERE user_id = $1 AND tenant_id = $2 AND is_active = true LIMIT 1`, user.ID, user.TenantID).Scan(&sid); err == nil {
			senderID = &sid
		}
	}

	loginID := uuid.NewString()
	token, err := uc.jwtService.GenerateTokenWithContext(user.ID, user.TenantID, user.Email, user.Role, driverID, senderID, loginID)
	if err != nil {
		return nil, errors.New("error generating token")
	}

	refreshToken, err := uc.jwtService.GenerateRefreshToken(user.ID, user.TenantID, user.Email, user.Role, driverID, senderID, loginID)
	if err != nil {
		return nil, errors.New("error generating refresh token")
	}

	// Persist hashed refresh token for immediate revocation on logout/suspension
	if uc.db != nil {
		_, saveErr := uc.db.Exec(`
			INSERT INTO refresh_tokens (user_id, tenant_id, token_hash, expires_at,login_session_id)
			VALUES ($1, $2, $3, $4,$5)
		`, user.ID, user.TenantID, security.HashToken(refreshToken), time.Now().UTC().Add(7*24*time.Hour), loginID)
		if saveErr != nil {
			return nil, saveErr
		}
	}

	return &LoginOutput{
		Token:        token,
		RefreshToken: refreshToken,
		User: UserResponse{
			ID:       user.ID,
			TenantID: user.TenantID,
			Name:     user.Name,
			LastName: user.LastName,
			Email:    user.Email,
			Role:     user.Role,
			DriverID: driverID,
			SenderID: senderID,
		},
		Tenant: tenantSummary,
	}, nil
}

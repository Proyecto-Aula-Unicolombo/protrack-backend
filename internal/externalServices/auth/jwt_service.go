package auth

import (
	"errors"
	"fmt"
	"github.com/google/uuid"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

const (
	TokenTypeAccess   = "access"
	TokenTypeRefresh  = "refresh"
	TokenTypeTracking = "tracking"
)

type UserClaims struct {
	LoginSession string `json:"sid,omitempty"`
	UserID       uint   `json:"user_id,omitempty"`
	TenantID     uint   `json:"tenant_id,omitempty"`
	Email        string `json:"email,omitempty"`
	Role         string `json:"role"` // "superadmin", "admin", "coord", "driver", "sender", "client"
	DriverID     *uint  `json:"driver_id,omitempty"`
	SenderID     *uint  `json:"sender_id,omitempty"`
	OrderID      *uint  `json:"order_id,omitempty"`
	NumPackage   string `json:"num_package,omitempty"`
	TokenType    string `json:"token_type"`
	jwt.RegisteredClaims
}

type JWTService struct {
	secretKey []byte
}

func NewJWTService(secretKey string) *JWTService {
	return &JWTService{
		secretKey: []byte(secretKey),
	}
}

func (s *JWTService) GenerateToken(userID uint, email, role string, driverID *uint) (string, error) {
	return s.GenerateTokenWithContext(userID, 1, email, role, driverID, nil)
}

var (
	ErrMissingTenantID = errors.New("tenant_id is required")
)

func (s *JWTService) GenerateTokenWithContext(userID, tenantID uint, email, role string, driverID, senderID *uint, session ...string) (string, error) {
	if tenantID == 0 {
		return "", ErrMissingTenantID
	}
	now := time.Now()
	claims := UserClaims{
		UserID:    userID,
		TenantID:  tenantID,
		Email:     email,
		Role:      role,
		DriverID:  driverID,
		SenderID:  senderID,
		TokenType: TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(now.Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   email,
			Issuer:    "protrack",
		},
	}

	if len(session) > 0 {
		claims.LoginSession = session[0]
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secretKey)
}

func (s *JWTService) GenerateRefreshToken(userID, tenantID uint, email, role string, driverID, senderID *uint, session ...string) (string, error) {
	if tenantID == 0 {
		return "", ErrMissingTenantID
	}
	now := time.Now()
	claims := UserClaims{
		UserID:    userID,
		TenantID:  tenantID,
		Email:     email,
		Role:      role,
		DriverID:  driverID,
		SenderID:  senderID,
		TokenType: TokenTypeRefresh,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(now.Add(7 * 24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   email,
			Issuer:    "protrack",
		},
	}

	if len(session) > 0 {
		claims.LoginSession = session[0]
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secretKey)
}

// GenerateTrackingToken mints a scoped read-only WebSocket token for a public B2C tracking session.
func (s *JWTService) GenerateTrackingToken(orderID uint, tenantID uint, numPackage string) (string, error) {
	if tenantID == 0 {
		return "", ErrMissingTenantID
	}
	now := time.Now()
	oid := orderID
	claims := UserClaims{
		TenantID:   tenantID,
		Role:       "client",
		OrderID:    &oid,
		NumPackage: numPackage,
		TokenType:  TokenTypeTracking,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(now.Add(4 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   numPackage,
			Issuer:    "protrack-tracking",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secretKey)
}

func (s *JWTService) ValidateToken(tokenString string) (*UserClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &UserClaims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return s.secretKey, nil
	})
	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(*UserClaims); ok && token.Valid {
		if claims.TenantID == 0 {
			return nil, ErrMissingTenantID
		}
		return claims, nil
	}

	return nil, errors.New("invalid token")
}

package usepackages

import (
	"context"
	"errors"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"
)

var (
	ErrInvalidAuthType        = errors.New("invalid authentication type")
	ErrMissingAuthCredentials = errors.New("missing authentication credentials")
)

type CheckAccessInput struct {
	Ctx        context.Context
	NumPackage *string
	PackageID  *uint
	AuthType   string `json:"-"` // "jwt" o "api_key"
	UserRole   string `json:"-"` // "superadmin", "admin", "coord", "driver", "sender"
	SenderID   *uint  `json:"-"` // ID del sender (para filtrar)
}

// CheckAccess enforces tenant isolation for ALL callers (superadmin sees all)
// and sender ownership for B2B senders / API keys.
func CheckAccess(pkg *entities.Package, input CheckAccessInput) error {
	if scope, ok := tenantctx.FromContext(input.Ctx); ok {
		if !scope.CanAccessTenant(pkg.TenantID) {
			return ErrAccessDenied
		}
		if scope.Role == "sender" && scope.SenderID != nil && pkg.SenderID != *scope.SenderID {
			return ErrAccessDenied
		}
	}

	switch input.AuthType {
	case "api_key":
		return checkAPIKeyAccess(pkg, input)

	case "jwt":
		if _, ok := tenantctx.FromContext(input.Ctx); !ok && input.UserRole != "superadmin" {
			return ErrAccessDenied
		}
		return nil

	default:
		return ErrInvalidAuthType
	}
}

func checkAPIKeyAccess(pkg *entities.Package, input CheckAccessInput) error {
	if input.SenderID == nil {
		return ErrMissingAuthCredentials
	}

	// Sender solo puede acceder a sus propios paquetes
	if pkg.SenderID != *input.SenderID {
		return ErrAccessDenied
	}

	return nil
}

func CheckBulkAccess(packages []*entities.Package, input CheckAccessInput) ([]*entities.Package, error) {
	var allowedPackages []*entities.Package

	for _, pkg := range packages {
		if err := CheckAccess(pkg, input); err == nil {
			allowedPackages = append(allowedPackages, pkg)
		}
	}

	return allowedPackages, nil
}

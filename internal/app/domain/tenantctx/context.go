package tenantctx

import (
	"context"
	"errors"
)

var (
	ErrMissingTenantContext = errors.New("missing tenant context")
	ErrCrossTenantAccess    = errors.New("cross-tenant access denied")
)

type ctxKey struct{}

// Scope represents the authenticated tenant and actor visibility scope for a request.
//   - SuperAdmin with FilterTenantID == 0 sees all tenants (global platform owner mode).
//   - SuperAdmin with FilterTenantID > 0 acts scoped to that tenant (switch/impersonation mode).
//   - Regular roles (admin, coord, driver, sender) are strictly locked to TenantID > 0.
type Scope struct {
	TenantID       uint // Home tenant ID from JWT/API key (always > 0 for authenticated users)
	FilterTenantID uint // Effective query filter (0 only when IsSuperAdmin && no tenant switch requested)
	IsSuperAdmin   bool
	UserID         uint
	Role           string
	DriverID       *uint
	SenderID       *uint
}

// EffectiveTenantID returns the tenant ID to use when reading/filtering.
// Returns (0, true) when a superadmin is operating globally across all tenants.
func (s Scope) EffectiveTenantID() (uint, bool) {
	if s.IsSuperAdmin {
		if s.FilterTenantID > 0 {
			return s.FilterTenantID, false
		}
		return 0, true
	}
	return s.TenantID, false
}

// WriteTenantID returns the concrete tenant ID to stamp on newly created records.
// Never returns 0 for a valid scope.
func (s Scope) WriteTenantID() (uint, error) {
	if s.IsSuperAdmin && s.FilterTenantID > 0 {
		return s.FilterTenantID, nil
	}
	if s.TenantID > 0 {
		return s.TenantID, nil
	}
	return 0, ErrMissingTenantContext
}

// CanAccessTenant verifies whether this scope can access a resource belonging to targetTenantID.
func (s Scope) CanAccessTenant(targetTenantID uint) bool {
	if s.IsSuperAdmin {
		if s.FilterTenantID > 0 {
			return targetTenantID == s.FilterTenantID
		}
		return true
	}
	return s.TenantID > 0 && targetTenantID == s.TenantID
}

// WithScope attaches Scope to a context.Context.
func WithScope(ctx context.Context, s Scope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKey{}, s)
}

// FromContext retrieves Scope from context, if present.
func FromContext(ctx context.Context) (Scope, bool) {
	if ctx == nil {
		return Scope{}, false
	}
	s, ok := ctx.Value(ctxKey{}).(Scope)
	if !ok {
		return Scope{}, false
	}
	return s, true
}

// RequireScope fails closed when no authenticated scope is present in context.
func RequireScope(ctx context.Context) (Scope, error) {
	s, ok := FromContext(ctx)
	if !ok {
		return Scope{}, ErrMissingTenantContext
	}
	if !s.IsSuperAdmin && s.TenantID == 0 {
		return Scope{}, ErrMissingTenantContext
	}
	return s, nil
}

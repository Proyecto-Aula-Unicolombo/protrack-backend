package usepackages_test

import (
	"context"
	usepackages "protrack-backend/internal/app/application/UsePackages"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"
	"testing"
)

func TestCheckAccessMultiTenant(t *testing.T) {
	pkgTenant1Sender10 := &entities.Package{ID: 100, TenantID: 1, SenderID: 10}
	sid10 := uint(10)
	sid99 := uint(99)

	// 1. Superadmin global sees any tenant's package
	superCtx := tenantctx.WithScope(context.Background(), tenantctx.Scope{
		TenantID: 1, IsSuperAdmin: true, Role: "superadmin",
	})
	if err := usepackages.CheckAccess(pkgTenant1Sender10, usepackages.CheckAccessInput{
		Ctx: superCtx, AuthType: "jwt", UserRole: "superadmin",
	}); err != nil {
		t.Fatalf("superadmin must access tenant 1 package, got %v", err)
	}

	// 2. Tenant 2 admin DENIED access to tenant 1 package
	admin2Ctx := tenantctx.WithScope(context.Background(), tenantctx.Scope{
		TenantID: 2, FilterTenantID: 2, Role: "admin",
	})
	if err := usepackages.CheckAccess(pkgTenant1Sender10, usepackages.CheckAccessInput{
		Ctx: admin2Ctx, AuthType: "jwt", UserRole: "admin",
	}); err == nil {
		t.Fatal("tenant 2 admin must NOT access tenant 1 package")
	}

	// 3. Tenant 1 sender 99 DENIED access to sender 10's package
	sender99Ctx := tenantctx.WithScope(context.Background(), tenantctx.Scope{
		TenantID: 1, FilterTenantID: 1, Role: "sender", SenderID: &sid99,
	})
	if err := usepackages.CheckAccess(pkgTenant1Sender10, usepackages.CheckAccessInput{
		Ctx: sender99Ctx, AuthType: "jwt", UserRole: "sender", SenderID: &sid99,
	}); err == nil {
		t.Fatal("sender 99 must NOT access sender 10's package")
	}

	// 4. Tenant 1 sender 10 ALLOWED access to own package
	sender10Ctx := tenantctx.WithScope(context.Background(), tenantctx.Scope{
		TenantID: 1, FilterTenantID: 1, Role: "sender", SenderID: &sid10,
	})
	if err := usepackages.CheckAccess(pkgTenant1Sender10, usepackages.CheckAccessInput{
		Ctx: sender10Ctx, AuthType: "api_key", UserRole: "sender", SenderID: &sid10,
	}); err != nil {
		t.Fatalf("sender 10 must access own package, got %v", err)
	}
}

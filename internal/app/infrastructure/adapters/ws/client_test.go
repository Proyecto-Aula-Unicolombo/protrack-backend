package ws

import (
	"protrack-backend/internal/externalServices/auth"
	"testing"
)

func TestClientTenantIsolation(t *testing.T) {
	hub := NewHub(auth.NewJWTService("secret-key-at-least-32-chars-long!"), []string{"*"})

	superClient := NewClient(nil, hub)
	superClient.applyVerifiedClaims(&auth.UserClaims{UserID: 1, TenantID: 1, Role: "superadmin"})

	adminT1 := NewClient(nil, hub)
	adminT1.applyVerifiedClaims(&auth.UserClaims{UserID: 2, TenantID: 1, Role: "admin"})

	adminT2 := NewClient(nil, hub)
	adminT2.applyVerifiedClaims(&auth.UserClaims{UserID: 3, TenantID: 2, Role: "admin"})

	if !superClient.canReceiveOrder(55, 2) {
		t.Fatal("superadmin must receive updates for any tenant")
	}
	if !superClient.canReceiveOrder(55, 0) {
		t.Fatal("superadmin must receive updates even when tenantID=0")
	}
	if adminT1.canReceiveOrder(55, 2) {
		t.Fatal("admin of tenant 1 must NOT receive tenant 2 order updates")
	}
	if adminT1.canReceiveOrder(55, 0) {
		t.Fatal("admin must fail closed when broadcast tenantID=0")
	}
	if !adminT2.canReceiveOrder(55, 2) {
		t.Fatal("admin of tenant 2 must receive tenant 2 order updates")
	}
	if adminT1.canReceiveRoleInTenant("admin", 2) {
		t.Fatal("admin T1 must NOT receive role broadcast for T2")
	}
	if !adminT2.canReceiveRoleInTenant("admin", 2) {
		t.Fatal("admin T2 must receive role broadcast for T2")
	}
}

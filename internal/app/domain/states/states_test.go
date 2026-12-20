package states_test

import (
	"protrack-backend/internal/app/domain/states"
	"testing"
)

func TestOrderStateMachine(t *testing.T) {
	if !states.CanTransitionOrder(states.OrderPending, states.OrderAssigned) {
		t.Fatal("pendiente -> asignada must be allowed")
	}
	if !states.CanTransitionOrder(states.OrderAssigned, states.OrderInTransit) {
		t.Fatal("asignada -> en camino must be allowed")
	}
	if !states.CanTransitionOrder(states.OrderInTransit, states.OrderDelivered) {
		t.Fatal("en camino -> entregado must be allowed")
	}
	if states.CanTransitionOrder(states.OrderDelivered, states.OrderPending) {
		t.Fatal("RN-20 violation: entregado -> pendiente must be forbidden")
	}
	if states.CanTransitionOrder(states.OrderDelivered, states.OrderInTransit) {
		t.Fatal("RN-20 violation: entregado -> en camino must be forbidden")
	}
	if states.CanTransitionOrder(states.OrderPending, states.OrderDelivered) {
		t.Fatal("pendiente -> entregado shortcut must be forbidden")
	}
	if !states.IsOrderTerminal(states.OrderDelivered) || !states.IsOrderTerminal(states.OrderCancelled) {
		t.Fatal("entregado and cancelado must be terminal")
	}
}

func TestNormalizeServiceType(t *testing.T) {
	cases := map[string]string{
		"estandar":         "Estándar",
		"Standard Delivery": "Estándar",
		"express":          "Express",
		"PREMIUM":          "Premium",
	}
	for in, want := range cases {
		got, ok := states.NormalizeServiceType(in)
		if !ok || got != want {
			t.Fatalf("NormalizeServiceType(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}
	if _, ok := states.NormalizeServiceType("invalid-tier"); ok {
		t.Fatal("expected invalid service type to fail")
	}
}

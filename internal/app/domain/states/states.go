package states

import "strings"

// Canonical Order statuses
const (
	OrderPending   = "pendiente"
	OrderAssigned  = "asignada"
	OrderInTransit = "en camino"
	OrderDelivered = "entregado"
	OrderIncident  = "incidente"
	OrderCancelled = "cancelado"
)

// Canonical Package statuses
const (
	PackagePending   = "pendiente"
	PackageAssigned  = "asignado"
	PackageInTransit = "en camino"
	PackageDelivered = "entregado"
	PackageIncident  = "incidente"
	PackageCancelled = "cancelado"
)

// Canonical Incident statuses
const (
	IncidentOpen       = "abierto"
	IncidentInProgress = "en_progreso"
	IncidentClosed     = "cerrado"
)

// Canonical Stop types
const (
	StopRest     = "Parada"
	StopPickup   = "Recogida"
	StopDelivery = "Entrega"
	StopIncident = "Incidente"
)

// Canonical User roles
const (
	RoleSuperAdmin = "superadmin"
	RoleAdmin      = "admin"
	RoleCoord      = "coord"
	RoleDriver     = "driver"
	RoleSender     = "sender"
)

var validOrderTransitions = map[string]map[string]bool{
	OrderPending: {
		OrderAssigned:  true,
		OrderCancelled: true,
	},
	OrderAssigned: {
		OrderPending:   true,
		OrderInTransit: true,
		OrderIncident:  true,
		OrderCancelled: true,
	},
	OrderInTransit: {
		OrderDelivered: true,
		OrderIncident:  true,
		OrderCancelled: true,
	},
	OrderIncident: {
		OrderAssigned:  true,
		OrderInTransit: true,
		OrderDelivered: true,
		OrderCancelled: true,
	},
	OrderDelivered: {},
	OrderCancelled: {},
}

func IsValidOrderStatus(status string) bool {
	_, ok := validOrderTransitions[status]
	return ok
}

func CanTransitionOrder(from, to string) bool {
	if from == to {
		return true
	}
	next, ok := validOrderTransitions[from]
	if !ok {
		return false
	}
	return next[to]
}

func IsOrderTerminal(status string) bool {
	return status == OrderDelivered || status == OrderCancelled
}

func IsValidRole(role string) bool {
	switch role {
	case RoleSuperAdmin, RoleAdmin, RoleCoord, RoleDriver, RoleSender:
		return true
	default:
		return false
	}
}

func IsValidIncidentStatus(status string) bool {
	switch status {
	case IncidentOpen, IncidentInProgress, IncidentClosed:
		return true
	default:
		return false
	}
}

func NormalizeServiceType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "estándar", "estandar", "standard", "standard delivery":
		return "Estándar", true
	case "express", "express delivery":
		return "Express", true
	case "premium", "premium delivery":
		return "Premium", true
	default:
		return "", false
	}
}

func IncidentStatusLabel(status string) string {
	switch status {
	case IncidentOpen:
		return "Abierto"
	case IncidentInProgress:
		return "En Progreso"
	case IncidentClosed:
		return "Cerrado"
	default:
		return status
	}
}

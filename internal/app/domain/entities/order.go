package entities

import "time"

type Order struct {
	ID                   uint
	TenantID             uint
	CreateAt             time.Time
	AssignedAt           *time.Time
	StartedAt            *time.Time
	CompletedAt          *time.Time
	EstimatedDeliveryAt  *time.Time
	Observation          *string
	Status               string
	TypeService          string
	DriverID             *uint
	VehicleID            *uint
	EstimatedDistanceKm  *float64
	EstimatedDurationMin *int
	Driver               *Driver
	Vehicle              *Vehicle
	PackageIDs           []uint
}

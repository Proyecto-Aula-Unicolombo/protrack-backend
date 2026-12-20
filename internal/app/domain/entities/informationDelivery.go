package entities

import "time"

type InformationDelivery struct {
	ID                 uint
	Observation        *string
	SignatureReceived  *string
	PhotoDelivery      string
	EvidenceHash       *string
	DeliveredLat       *float64
	DeliveredLng       *float64
	DeliveredAt        *time.Time
	ReasonCancellation *string
	PackageID          uint
	Package            *Package
}

package events

import "time"

const (
	EventIncidentReport = "report.incident"
	EventDeliveryReport = "report.delivery"
	EventErrorAlert     = "report.error"
)

type ReportGeneratedEvent struct {
	EventType  string    `json:"event_type"`
	OccurredAt time.Time `json:"occurred_at"`

	PackageID  uint   `json:"package_id"`
	NumPackage string `json:"num_package"`
	Status     string `json:"status"`

	Origin      string `json:"origin"`
	Destination string `json:"destination"`

	InformationDeliveryID uint     `json:"information_delivery_id"`
	Observation           *string  `json:"observation,omitempty"`
	ReasonCancellation    *string  `json:"reason_cancellation,omitempty"`
	PhotoDelivery         string   `json:"photo_delivery,omitempty"`
	SignatureReceived     *string  `json:"signature_received,omitempty"`
	EvidenceHash          *string  `json:"evidence_hash,omitempty"`
	DeliveredLat          *float64 `json:"delivered_lat,omitempty"`
	DeliveredLng          *float64 `json:"delivered_lng,omitempty"`

	SenderID    uint   `json:"sender_id"`
	SenderName  string `json:"sender_name"`
	SenderEmail string `json:"sender_email"`

	CoordinatorEmail string `json:"coordinator_email"`
}

type ErrorAlertEvent struct {
	EventType        string    `json:"event_type"`
	OccurredAt       time.Time `json:"occurred_at"`
	PackageID        uint      `json:"package_id"`
	Reason           string    `json:"reason"`
	CoordinatorEmail string    `json:"coordinator_email,omitempty"`
}

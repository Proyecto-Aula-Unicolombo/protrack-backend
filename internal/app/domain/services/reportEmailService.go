package services

import (
	"fmt"
	"log"
	"protrack-backend/internal/app/domain/events"
	"protrack-backend/internal/app/domain/ports/output"
)

type ReportEmailService struct {
	notifier         output.EmailNotifier
	coordinatorEmail string
	urlSigner        func(string) string
}

func NewReportEmailService(notifier output.EmailNotifier, coordinatorEmail string) *ReportEmailService {
	return &ReportEmailService{
		notifier:         notifier,
		coordinatorEmail: coordinatorEmail,
	}
}

func (s *ReportEmailService) SetURLSigner(signer func(string) string) {
	s.urlSigner = signer
}

func (s *ReportEmailService) HandleReportEvent(evt *events.ReportGeneratedEvent) error {
	payload := *evt
	if payload.CoordinatorEmail == "" {
		payload.CoordinatorEmail = s.coordinatorEmail
	}
	if s.urlSigner != nil {
		if payload.PhotoDelivery != "" {
			payload.PhotoDelivery = s.urlSigner(payload.PhotoDelivery)
		}
		if payload.SignatureReceived != nil && *payload.SignatureReceived != "" {
			signedSig := s.urlSigner(*payload.SignatureReceived)
			payload.SignatureReceived = &signedSig
		}
	}
	log.Printf("[EMAIL_SERVICE] Procesando [%s] pkg#%d -> %s", payload.EventType, payload.PackageID, payload.SenderEmail)

	switch payload.EventType {
	case events.EventIncidentReport:
		return s.notifier.SendIncidentReport(&payload)
	case events.EventDeliveryReport:
		return s.notifier.SendDeliveryReport(&payload)
	default:
		return fmt.Errorf("tipo de evento desconocido: %s", payload.EventType)
	}
}

func (s *ReportEmailService) HandleErrorAlert(evt *events.ErrorAlertEvent) error {
	log.Printf("[EMAIL_SERVICE] Alerta de error pkg#%d: %s", evt.PackageID, evt.Reason)

	coordEmail := evt.CoordinatorEmail
	if coordEmail == "" {
		coordEmail = s.coordinatorEmail
	}

	reportEvt := &events.ReportGeneratedEvent{
		EventType:        events.EventErrorAlert,
		PackageID:        evt.PackageID,
		OccurredAt:       evt.OccurredAt,
		CoordinatorEmail: coordEmail,
	}
	return s.notifier.SendErrorAlert(reportEvt, evt.Reason)
}

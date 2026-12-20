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
}

func NewReportEmailService(notifier output.EmailNotifier, coordinatorEmail string) *ReportEmailService {
	return &ReportEmailService{
		notifier:         notifier,
		coordinatorEmail: coordinatorEmail,
	}
}

func (s *ReportEmailService) HandleReportEvent(evt *events.ReportGeneratedEvent) error {
	if evt.CoordinatorEmail == "" {
		evt.CoordinatorEmail = s.coordinatorEmail
	}
	log.Printf("[EMAIL_SERVICE] Procesando [%s] pkg#%d -> %s", evt.EventType, evt.PackageID, evt.SenderEmail)

	switch evt.EventType {
	case events.EventIncidentReport:
		return s.notifier.SendIncidentReport(evt)
	case events.EventDeliveryReport:
		return s.notifier.SendDeliveryReport(evt)
	default:
		return fmt.Errorf("tipo de evento desconocido: %s", evt.EventType)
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

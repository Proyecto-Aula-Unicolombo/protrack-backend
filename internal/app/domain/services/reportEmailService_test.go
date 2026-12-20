package services

import (
	"testing"

	"protrack-backend/internal/app/domain/events"
)

type stubNotifier struct {
	delivery *events.ReportGeneratedEvent
	incident *events.ReportGeneratedEvent
}

func (n *stubNotifier) SendIncidentReport(evt *events.ReportGeneratedEvent) error {
	cp := *evt
	n.incident = &cp
	return nil
}

func (n *stubNotifier) SendDeliveryReport(evt *events.ReportGeneratedEvent) error {
	cp := *evt
	n.delivery = &cp
	return nil
}

func (n *stubNotifier) SendErrorAlert(evt *events.ReportGeneratedEvent, reason string) error {
	return nil
}

func (n *stubNotifier) SendCoordinatorCopy(evt *events.ReportGeneratedEvent) error {
	return nil
}

func TestReportEmailServiceSignsMediaURLsWithoutMutatingEvent(t *testing.T) {
	notifier := &stubNotifier{}
	svc := NewReportEmailService(notifier, "coord@protrack.co")
	svc.SetURLSigner(func(raw string) string {
		return raw + "?Signature=test"
	})

	sig := "https://cdn.example.com/signatures/s.png"
	evt := &events.ReportGeneratedEvent{
		EventType:         events.EventDeliveryReport,
		PackageID:         1,
		SenderEmail:       "a@b.co",
		PhotoDelivery:     "https://cdn.example.com/pod/p.jpg",
		SignatureReceived: &sig,
	}

	if err := svc.HandleReportEvent(evt); err != nil {
		t.Fatalf("HandleReportEvent: %v", err)
	}
	if notifier.delivery == nil {
		t.Fatal("expected delivery email sent")
	}
	if notifier.delivery.PhotoDelivery != "https://cdn.example.com/pod/p.jpg?Signature=test" {
		t.Fatalf("unexpected PhotoDelivery: %q", notifier.delivery.PhotoDelivery)
	}
	if notifier.delivery.SignatureReceived == nil || *notifier.delivery.SignatureReceived != sig+"?Signature=test" {
		t.Fatalf("unexpected SignatureReceived: %v", notifier.delivery.SignatureReceived)
	}
	if evt.PhotoDelivery != "https://cdn.example.com/pod/p.jpg" || *evt.SignatureReceived != sig {
		t.Fatal("HandleReportEvent must not mutate input event URLs")
	}
}

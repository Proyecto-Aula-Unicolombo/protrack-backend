package sqsadapter

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"protrack-backend/internal/app/domain/events"
	awssqs "protrack-backend/internal/app/infrastructure/aws/sqs"
)

func TestEventPublisherSQSRouting(t *testing.T) {
	var (
		mu       sync.Mutex
		received = map[string][]string{}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		mu.Lock()
		received[r.URL.Path] = append(received[r.URL.Path], form.Get("MessageBody"))
		mu.Unlock()
		_, _ = w.Write([]byte(`<SendMessageResponse><SendMessageResult><MessageId>1</MessageId></SendMessageResult></SendMessageResponse>`))
	}))
	defer srv.Close()

	client, err := awssqs.NewClient("us-east-2", "AKIA", "SECRET", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	queues := awssqs.Queues{
		Incidents:  srv.URL + "/inc",
		Deliveries: srv.URL + "/del",
		Errors:     srv.URL + "/err",
	}

	if _, err := NewEventPublisherSQS(nil, queues); err == nil {
		t.Fatal("expected error for nil client")
	}
	if _, err := NewEventPublisherSQS(client, awssqs.Queues{}); err == nil {
		t.Fatal("expected error for invalid queues")
	}

	pub, err := NewEventPublisherSQS(client, queues)
	if err != nil {
		t.Fatalf("NewEventPublisherSQS: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := pub.PublishReportGenerated(&events.ReportGeneratedEvent{
		EventType:  events.EventIncidentReport,
		OccurredAt: now,
		PackageID:  10,
		NumPackage: "PKG-10",
	}); err != nil {
		t.Fatalf("publish incident: %v", err)
	}
	if err := pub.PublishReportGenerated(&events.ReportGeneratedEvent{
		EventType:  events.EventDeliveryReport,
		OccurredAt: now,
		PackageID:  11,
		NumPackage: "PKG-11",
	}); err != nil {
		t.Fatalf("publish delivery: %v", err)
	}
	if err := pub.PublishErrorAlert(&events.ErrorAlertEvent{
		EventType:  events.EventErrorAlert,
		OccurredAt: now,
		PackageID:  12,
		Reason:     "boom",
	}); err != nil {
		t.Fatalf("publish error alert: %v", err)
	}
	if err := pub.PublishRaw("report.unknown", []byte(`{}`)); err == nil {
		t.Fatal("expected error for unknown routing key")
	}

	mu.Lock()
	defer mu.Unlock()

	if len(received["/inc"]) != 1 || len(received["/del"]) != 1 || len(received["/err"]) != 1 {
		t.Fatalf("unexpected queue counts: %+v", received)
	}
	var incEvt events.ReportGeneratedEvent
	if err := json.Unmarshal([]byte(received["/inc"][0]), &incEvt); err != nil || incEvt.PackageID != 10 {
		t.Fatalf("incident body mismatch: %q err=%v", received["/inc"][0], err)
	}
	var delEvt events.ReportGeneratedEvent
	if err := json.Unmarshal([]byte(received["/del"][0]), &delEvt); err != nil || delEvt.PackageID != 11 {
		t.Fatalf("delivery body mismatch: %q err=%v", received["/del"][0], err)
	}
	var errEvt events.ErrorAlertEvent
	if err := json.Unmarshal([]byte(received["/err"][0]), &errEvt); err != nil || errEvt.PackageID != 12 || errEvt.Reason != "boom" {
		t.Fatalf("error body mismatch: %q err=%v", received["/err"][0], err)
	}
}

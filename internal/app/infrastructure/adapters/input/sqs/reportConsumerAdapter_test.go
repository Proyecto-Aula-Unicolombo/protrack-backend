package sqsconsumer

import (
	"context"
	"encoding/xml"
	"errors"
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

type fakeHandler struct {
	mu      sync.Mutex
	reports []*events.ReportGeneratedEvent
	alerts  []*events.ErrorAlertEvent
	errFor  uint
}

func (h *fakeHandler) HandleReportEvent(evt *events.ReportGeneratedEvent) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.errFor != 0 && evt.PackageID == h.errFor {
		return errors.New("smtp failure")
	}
	h.reports = append(h.reports, evt)
	return nil
}

func (h *fakeHandler) HandleErrorAlert(evt *events.ErrorAlertEvent) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.alerts = append(h.alerts, evt)
	return nil
}

type fakeSQSServer struct {
	mu      sync.Mutex
	queues  map[string][]awssqs.Message
	deleted map[string][]string
	failAll bool
}

func newFakeSQSServer() *fakeSQSServer {
	return &fakeSQSServer{
		queues:  map[string][]awssqs.Message{},
		deleted: map[string][]string{},
	}
}

func (s *fakeSQSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(raw))
	action := form.Get("Action")

	s.mu.Lock()
	fail := s.failAll
	s.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`<ErrorResponse><Error><Code>InternalError</Code><Message>down</Message></Error></ErrorResponse>`))
		return
	}

	switch action {
	case "GetQueueAttributes":
		_, _ = w.Write([]byte(`<GetQueueAttributesResponse><GetQueueAttributesResult><Attribute><Name>QueueArn</Name><Value>arn:aws:sqs:us-east-2:123:q</Value></Attribute></GetQueueAttributesResult></GetQueueAttributesResponse>`))
	case "ReceiveMessage":
		s.mu.Lock()
		msgs := s.queues[r.URL.Path]
		s.queues[r.URL.Path] = nil
		s.mu.Unlock()

		type xmlMsg struct {
			MessageID     string `xml:"MessageId"`
			ReceiptHandle string `xml:"ReceiptHandle"`
			Body          string `xml:"Body"`
		}
		var out struct {
			XMLName xml.Name `xml:"ReceiveMessageResponse"`
			Result  struct {
				Messages []xmlMsg `xml:"Message"`
			} `xml:"ReceiveMessageResult"`
		}
		for _, m := range msgs {
			out.Result.Messages = append(out.Result.Messages, xmlMsg{
				MessageID:     m.MessageID,
				ReceiptHandle: m.ReceiptHandle,
				Body:          m.Body,
			})
		}
		_ = xml.NewEncoder(w).Encode(out)
	case "DeleteMessage":
		s.mu.Lock()
		s.deleted[r.URL.Path] = append(s.deleted[r.URL.Path], form.Get("ReceiptHandle"))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`<DeleteMessageResponse/>`))
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func TestReportConsumerSQSProcessesAndRetriesViaVisibility(t *testing.T) {
	fake := newFakeSQSServer()
	fake.queues["/inc"] = []awssqs.Message{
		{MessageID: "inc-ok", ReceiptHandle: "rh-inc-ok", Body: `{"event_type":"report.incident","package_id":1}`},
		{MessageID: "inc-bad-json", ReceiptHandle: "rh-inc-bad", Body: `{invalid`},
	}
	fake.queues["/del"] = []awssqs.Message{
		{MessageID: "del-ok", ReceiptHandle: "rh-del-ok", Body: `{"event_type":"report.delivery","package_id":2}`},
		{MessageID: "del-fail", ReceiptHandle: "rh-del-fail", Body: `{"event_type":"report.delivery","package_id":99}`},
	}
	fake.queues["/err"] = []awssqs.Message{
		{MessageID: "err-ok", ReceiptHandle: "rh-err-ok", Body: `{"event_type":"report.error","package_id":3,"reason":"missing email"}`},
	}

	srv := httptest.NewServer(fake)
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
	handler := &fakeHandler{errFor: 99}

	consumer, err := NewReportConsumerSQS(client, queues, handler, ConsumerSettings{
		MaxMessages:         5,
		WaitTimeSeconds:     0,
		VisibilityTimeout:   30,
		ErrorBackoffSeconds: 1,
	})
	if err != nil {
		t.Fatalf("NewReportConsumerSQS: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := consumer.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := consumer.Start(ctx); err == nil {
		t.Fatal("expected error starting already-started consumer")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		fake.mu.Lock()
		done := len(fake.deleted["/inc"]) == 1 && len(fake.deleted["/del"]) == 1 && len(fake.deleted["/err"]) == 1
		fake.mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify health flips false when SQS returns errors and recovers
	fake.mu.Lock()
	fake.failAll = true
	fake.mu.Unlock()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && consumer.Healthy() {
		time.Sleep(20 * time.Millisecond)
	}
	if consumer.Healthy() {
		t.Fatal("expected consumer Healthy() to become false during SQS outage")
	}

	fake.mu.Lock()
	fake.failAll = false
	fake.mu.Unlock()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !consumer.Healthy() {
		time.Sleep(20 * time.Millisecond)
	}
	if !consumer.Healthy() {
		t.Fatal("expected consumer Healthy() to recover after SQS outage")
	}

	consumer.Close()

	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.reports) != 2 || len(handler.alerts) != 1 {
		t.Fatalf("unexpected handled counts: reports=%d alerts=%d", len(handler.reports), len(handler.alerts))
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.deleted["/inc"]) != 1 || fake.deleted["/inc"][0] != "rh-inc-ok" {
		t.Fatalf("expected only inc-ok deleted, got %v", fake.deleted["/inc"])
	}
	if len(fake.deleted["/del"]) != 1 || fake.deleted["/del"][0] != "rh-del-ok" {
		t.Fatalf("expected only del-ok deleted, got %v", fake.deleted["/del"])
	}
	if len(fake.deleted["/err"]) != 1 || fake.deleted["/err"][0] != "rh-err-ok" {
		t.Fatalf("expected only err-ok deleted, got %v", fake.deleted["/err"])
	}
}

func TestReportConsumerSQSStartFailureIsRetryable(t *testing.T) {
	fake := newFakeSQSServer()
	fake.failAll = true
	srv := httptest.NewServer(fake)
	defer srv.Close()

	client, _ := awssqs.NewClient("us-east-2", "AKIA", "SECRET", "")
	queues := awssqs.Queues{
		Incidents:  srv.URL + "/inc",
		Deliveries: srv.URL + "/del",
		Errors:     srv.URL + "/err",
	}
	consumer, err := NewReportConsumerSQS(client, queues, &fakeHandler{}, ConsumerSettings{WaitTimeSeconds: 0})
	if err != nil {
		t.Fatalf("NewReportConsumerSQS: %v", err)
	}

	if err := consumer.Start(context.Background()); err == nil {
		t.Fatal("expected Start error when queues are unreachable")
	}

	fake.mu.Lock()
	fake.failAll = false
	fake.mu.Unlock()

	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("expected retry Start to succeed, got %v", err)
	}
	consumer.Close()
}

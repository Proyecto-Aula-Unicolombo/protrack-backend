package utils

import (
	"bufio"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"protrack-backend/internal/app/domain/events"
	sqsoutput "protrack-backend/internal/app/infrastructure/adapters/output/sqs"
	awssqs "protrack-backend/internal/app/infrastructure/aws/sqs"
	"protrack-backend/internal/app/infrastructure/config"
)

type fakeSMTP struct {
	ln       net.Listener
	port     int
	mu       sync.Mutex
	messages []string
	done     chan struct{}
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake smtp: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	s := &fakeSMTP{ln: ln, port: port, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handleConn(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-s.done
	})
	return s
}

func (s *fakeSMTP) handleConn(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	_, _ = fmt.Fprint(conn, "220 fake-smtp ready\r\n")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			_, _ = fmt.Fprint(conn, "250 fake-smtp\r\n")
		case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
			_, _ = fmt.Fprint(conn, "250 OK\r\n")
		case upper == "DATA":
			_, _ = fmt.Fprint(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
			var msg strings.Builder
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				msg.WriteString(dataLine)
			}
			s.mu.Lock()
			s.messages = append(s.messages, msg.String())
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "250 queued\r\n")
		case upper == "QUIT":
			_, _ = fmt.Fprint(conn, "221 bye\r\n")
			return
		default:
			_, _ = fmt.Fprint(conn, "250 OK\r\n")
		}
	}
}

func (s *fakeSMTP) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func TestInitServicesMessagingInvalidAndMisconfiguredSQS(t *testing.T) {
	smtpSrv := startFakeSMTP(t)
	base := config.Config{
		CoordinatorEmail: "coord@protrack.co",
		SMTP:             config.SMTPConfig{Host: "127.0.0.1", Port: smtpSrv.port, From: "noreply@protrack.co"},
	}

	bad := base
	bad.QueueProvider = "kafka"
	if _, err := InitServicesMessaging(context.Background(), &bad, nil); err == nil {
		t.Fatal("expected error for invalid QUEUE_PROVIDER")
	}

	missingCreds := base
	missingCreds.QueueProvider = "sqs"
	missingCreds.SQS = config.SQSConfig{Region: "us-east-2"}
	if _, err := InitServicesMessaging(context.Background(), &missingCreds, nil); err == nil {
		t.Fatal("expected fail-fast error for SQS without credentials")
	}

	missingURLs := base
	missingURLs.QueueProvider = "sqs"
	missingURLs.SQS = config.SQSConfig{Region: "us-east-2", AccessKey: "AKIA", SecretKey: "SECRET"}
	if _, err := InitServicesMessaging(context.Background(), &missingURLs, nil); err == nil {
		t.Fatal("expected fail-fast error for SQS without queue URLs")
	}
}

func TestInitServicesMessagingDirectAndRabbitFallback(t *testing.T) {
	smtpSrv := startFakeSMTP(t)
	cfg := &config.Config{
		QueueProvider:    "direct",
		CoordinatorEmail: "coord@protrack.co",
		SMTP:             config.SMTPConfig{Host: "127.0.0.1", Port: smtpSrv.port, From: "noreply@protrack.co"},
	}

	bundle, err := InitServicesMessaging(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("direct InitServicesMessaging: %v", err)
	}
	defer bundle.Close()
	if bundle.QueueProvider != "direct" || !bundle.QueueHealthy() || bundle.RabbitHealthy() {
		t.Fatalf("unexpected direct bundle state: provider=%q queue=%v rabbit=%v", bundle.QueueProvider, bundle.QueueHealthy(), bundle.RabbitHealthy())
	}

	// Unreachable RabbitMQ falls back to direct SMTP without crashing startup
	rmqCfg := &config.Config{
		QueueProvider:    "rabbitmq",
		CoordinatorEmail: "coord@protrack.co",
		RabbitMQ:         config.RabbitMQConfig{URL: "amqp://guest:guest@127.0.0.1:1/"},
		SMTP:             config.SMTPConfig{Host: "127.0.0.1", Port: smtpSrv.port, From: "noreply@protrack.co"},
	}
	rmqBundle, err := InitServicesMessaging(context.Background(), rmqCfg, nil)
	if err != nil {
		t.Fatalf("rabbitmq fallback InitServicesMessaging: %v", err)
	}
	defer rmqBundle.Close()
	if rmqBundle.QueueProvider != "rabbitmq" || rmqBundle.QueueHealthy() || rmqBundle.RabbitHealthy() {
		t.Fatalf("unexpected fallback bundle state: provider=%q queue=%v rabbit=%v", rmqBundle.QueueProvider, rmqBundle.QueueHealthy(), rmqBundle.RabbitHealthy())
	}
}

func TestInitServicesMessagingSQSEndToEnd(t *testing.T) {
	smtpSrv := startFakeSMTP(t)

	var (
		mu      sync.Mutex
		queues  = map[string][]awssqs.Message{}
		deleted = map[string]int{}
		nextID  int
	)
	sqsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		switch form.Get("Action") {
		case "GetQueueAttributes":
			_, _ = w.Write([]byte(`<GetQueueAttributesResponse><GetQueueAttributesResult><Attribute><Name>QueueArn</Name><Value>arn:aws:sqs:us-east-2:123:q</Value></Attribute></GetQueueAttributesResult></GetQueueAttributesResponse>`))
		case "SendMessage":
			mu.Lock()
			nextID++
			id := fmt.Sprintf("m-%d", nextID)
			queues[r.URL.Path] = append(queues[r.URL.Path], awssqs.Message{
				MessageID:     id,
				ReceiptHandle: "rh-" + id,
				Body:          form.Get("MessageBody"),
			})
			mu.Unlock()
			_, _ = w.Write([]byte(`<SendMessageResponse><SendMessageResult><MessageId>` + id + `</MessageId></SendMessageResult></SendMessageResponse>`))
		case "ReceiveMessage":
			mu.Lock()
			msgs := queues[r.URL.Path]
			queues[r.URL.Path] = nil
			mu.Unlock()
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
			mu.Lock()
			deleted[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write([]byte(`<DeleteMessageResponse/>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer sqsSrv.Close()

	cfg := &config.Config{
		QueueProvider:    "sqs",
		CoordinatorEmail: "coord@protrack.co",
		SMTP:             config.SMTPConfig{Host: "127.0.0.1", Port: smtpSrv.port, From: "noreply@protrack.co"},
		SQS: config.SQSConfig{
			Region:              "us-east-2",
			AccessKey:           "AKIA",
			SecretKey:           "SECRET",
			QueueIncidentsURL:   sqsSrv.URL + "/inc",
			QueueDeliveriesURL:  sqsSrv.URL + "/del",
			QueueErrorsURL:      sqsSrv.URL + "/err",
			VisibilityTimeout:   30,
			WaitTimeSeconds:     0,
			MaxMessages:         5,
			ErrorBackoffSeconds: 1,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	bundle, err := InitServicesMessaging(ctx, cfg, nil)
	if err != nil {
		cancel()
		t.Fatalf("SQS InitServicesMessaging: %v", err)
	}
	if bundle.QueueProvider != "sqs" || !bundle.QueueHealthy() || bundle.RabbitHealthy() {
		cancel()
		bundle.Close()
		t.Fatalf("unexpected SQS bundle state: provider=%q queue=%v rabbit=%v", bundle.QueueProvider, bundle.QueueHealthy(), bundle.RabbitHealthy())
	}

	client, _ := awssqs.NewClient("us-east-2", "AKIA", "SECRET", "")
	pub, err := sqsoutput.NewEventPublisherSQS(client, awssqs.Queues{
		Incidents:  cfg.SQS.QueueIncidentsURL,
		Deliveries: cfg.SQS.QueueDeliveriesURL,
		Errors:     cfg.SQS.QueueErrorsURL,
	})
	if err != nil {
		cancel()
		bundle.Close()
		t.Fatalf("NewEventPublisherSQS: %v", err)
	}

	if err := pub.PublishReportGenerated(&events.ReportGeneratedEvent{
		EventType:        events.EventDeliveryReport,
		OccurredAt:       time.Now().UTC(),
		PackageID:        77,
		NumPackage:       "PT-77",
		Status:           "entregado",
		SenderName:       "Cliente Test",
		SenderEmail:      "cliente@test.co",
		CoordinatorEmail: "coord@protrack.co",
	}); err != nil {
		cancel()
		bundle.Close()
		t.Fatalf("PublishReportGenerated: %v", err)
	}
	if err := pub.PublishErrorAlert(&events.ErrorAlertEvent{
		EventType:        events.EventErrorAlert,
		OccurredAt:       time.Now().UTC(),
		PackageID:        78,
		Reason:           "fallo de prueba",
		CoordinatorEmail: "coord@protrack.co",
	}); err != nil {
		cancel()
		bundle.Close()
		t.Fatalf("PublishErrorAlert: %v", err)
	}

	// Expect 3 emails: delivery to sender, copy to coordinator, error alert to coordinator
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		dels := deleted["/del"]
		errs := deleted["/err"]
		mu.Unlock()
		if dels == 1 && errs == 1 && smtpSrv.count() >= 3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	cancel()
	bundle.Close()

	mu.Lock()
	defer mu.Unlock()
	if deleted["/del"] != 1 || deleted["/err"] != 1 {
		t.Fatalf("expected /del and /err messages deleted, got %v", deleted)
	}
	if smtpSrv.count() != 3 {
		t.Fatalf("expected 3 SMTP messages delivered, got %d", smtpSrv.count())
	}
}

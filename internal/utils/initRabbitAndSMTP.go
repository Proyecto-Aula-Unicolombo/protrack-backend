package utils

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"

	"protrack-backend/internal/app/domain/events"
	"protrack-backend/internal/app/domain/ports/output"
	"protrack-backend/internal/app/domain/services"
	"protrack-backend/internal/app/infrastructure/adapters"
	"protrack-backend/internal/app/infrastructure/adapters/input/rabbitmq"
	sqsinput "protrack-backend/internal/app/infrastructure/adapters/input/sqs"
	adaptersOutput "protrack-backend/internal/app/infrastructure/adapters/output"
	"protrack-backend/internal/app/infrastructure/adapters/output/smtp"
	sqsoutput "protrack-backend/internal/app/infrastructure/adapters/output/sqs"
	awssqs "protrack-backend/internal/app/infrastructure/aws/sqs"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/outbox"

	amqp "github.com/rabbitmq/amqp091-go"
)

// directFallbackPublisher processes events asynchronously in-process if RabbitMQ is unreachable.
type directFallbackPublisher struct {
	emailSvc *services.ReportEmailService
}

func (d *directFallbackPublisher) PublishReportGenerated(evt *events.ReportGeneratedEvent) error {
	go func() {
		if err := d.emailSvc.HandleReportEvent(evt); err != nil {
			log.Printf("[FALLBACK EMAIL] error enviando reporte pkg#%d: %v", evt.PackageID, err)
		}
	}()
	return nil
}

func (d *directFallbackPublisher) PublishErrorAlert(evt *events.ErrorAlertEvent) error {
	go func() {
		if err := d.emailSvc.HandleErrorAlert(evt); err != nil {
			log.Printf("[FALLBACK EMAIL] error enviando alerta pkg#%d: %v", evt.PackageID, err)
		}
	}()
	return nil
}

type MessagingBundle struct {
	GenerateReportSvc *services.GenerateReportService
	OutboxSvc         *outbox.OutboxService
	EmailSender       *smtp.EmailSender
	QueueProvider     string
	QueueHealthy      func() bool
	RabbitHealthy     func() bool
	Close             func()
}

func InitServicesMessaging(ctx context.Context, cfg *config.Config, db *sql.DB, urlSigner ...func(string) string) (*MessagingBundle, error) {
	emailSender, err := smtp.NewEmailSender(&cfg.SMTP)
	if err != nil {
		return nil, err
	}

	dataFetcher := adapters.NewReportDataFetcherPostgres(db, cfg.CoordinatorEmail)
	reportEmailSvc := services.NewReportEmailService(emailSender, cfg.CoordinatorEmail)
	if len(urlSigner) > 0 && urlSigner[0] != nil {
		reportEmailSvc.SetURLSigner(urlSigner[0])
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.QueueProvider))
	if provider == "" {
		provider = "rabbitmq"
	}

	var (
		eventPub      output.EventPublisher
		outboxSvc     *outbox.OutboxService
		queueHealthy  func() bool
		rabbitHealthy func() bool
		closeFn       func()
	)

	switch provider {
	case "sqs":
		sqsClient, err := awssqs.NewClient(
			cfg.SQS.Region,
			cfg.SQS.AccessKey,
			cfg.SQS.SecretKey,
			cfg.SQS.SessionToken,
		)
		if err != nil {
			return nil, fmt.Errorf("configurando cliente SQS: %w", err)
		}
		queues := awssqs.Queues{
			Incidents:  cfg.SQS.QueueIncidentsURL,
			Deliveries: cfg.SQS.QueueDeliveriesURL,
			Errors:     cfg.SQS.QueueErrorsURL,
		}
		sqsPub, err := sqsoutput.NewEventPublisherSQS(sqsClient, queues)
		if err != nil {
			return nil, fmt.Errorf("configurando publisher SQS: %w", err)
		}
		sqsConsumer, err := sqsinput.NewReportConsumerSQS(sqsClient, queues, reportEmailSvc, sqsinput.ConsumerSettings{
			MaxMessages:         cfg.SQS.MaxMessages,
			WaitTimeSeconds:     cfg.SQS.WaitTimeSeconds,
			VisibilityTimeout:   cfg.SQS.VisibilityTimeout,
			ErrorBackoffSeconds: cfg.SQS.ErrorBackoffSeconds,
		})
		if err != nil {
			return nil, fmt.Errorf("configurando consumer SQS: %w", err)
		}
		if err := sqsConsumer.Start(ctx); err != nil {
			return nil, fmt.Errorf("iniciando consumers SQS: %w", err)
		}

		eventPub = sqsPub
		if db != nil {
			outboxSvc = outbox.NewOutboxService(db, sqsPub)
			outboxSvc.StartWorker(ctx)
		}
		queueHealthy = sqsConsumer.Healthy
		rabbitHealthy = func() bool { return false }
		closeFn = sqsConsumer.Close

	case "direct":
		log.Println("[QUEUE] Proveedor direct activo; enviando correos directamente por SMTP")
		eventPub = &directFallbackPublisher{emailSvc: reportEmailSvc}
		queueHealthy = func() bool { return true }
		rabbitHealthy = func() bool { return false }
		closeFn = func() {}

	case "rabbitmq":
		var (
			conn     *amqp.Connection
			rmqPub   *adaptersOutput.EventPublisherRabbitMQ
			consumer *rabbitmq.ReportConsumerRabbitMQ
		)

		conn, err = amqp.Dial(cfg.RabbitMQ.URL)
		if err != nil {
			log.Printf("[RABBITMQ] No disponible al inicio (%v); activando fallback directo SMTP", err)
			eventPub = &directFallbackPublisher{emailSvc: reportEmailSvc}
		} else {
			rmqPub, err = adaptersOutput.NewEventPublisherRabbitMQ(conn)
			if err != nil {
				log.Printf("[RABBITMQ] Error configurando topología (%v); activando fallback directo SMTP", err)
				_ = conn.Close()
				conn = nil
				eventPub = &directFallbackPublisher{emailSvc: reportEmailSvc}
			} else {
				consumer = rabbitmq.NewReportConsumerRabbitMQ(conn, reportEmailSvc)
				if err := consumer.Start(ctx); err != nil {
					log.Printf("[RABBITMQ] Error iniciando consumers (%v)", err)
				}
				eventPub = rmqPub
				if db != nil {
					outboxSvc = outbox.NewOutboxService(db, rmqPub)
					outboxSvc.StartWorker(ctx)
				}
			}
		}

		rabbitHealthy = func() bool {
			return conn != nil && !conn.IsClosed()
		}
		queueHealthy = rabbitHealthy
		closeFn = func() {
			if consumer != nil {
				consumer.Close()
			}
			if rmqPub != nil {
				rmqPub.Close()
			}
			if conn != nil {
				_ = conn.Close()
			}
		}

	default:
		return nil, fmt.Errorf("proveedor de cola inválido %q (valores permitidos: sqs, rabbitmq, direct)", provider)
	}

	generateReportSvc := services.NewGenerateReportsService(dataFetcher, eventPub)

	return &MessagingBundle{
		GenerateReportSvc: generateReportSvc,
		OutboxSvc:         outboxSvc,
		EmailSender:       emailSender,
		QueueProvider:     provider,
		QueueHealthy:      queueHealthy,
		RabbitHealthy:     rabbitHealthy,
		Close:             closeFn,
	}, nil
}

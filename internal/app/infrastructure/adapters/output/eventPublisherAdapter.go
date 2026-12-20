package output

import (
	"context"
	"encoding/json"
	"fmt"
	"protrack-backend/internal/app/domain/events"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ExchangeName       = "reports.exchange"
	DeadletterExchange = "reports.dlx"

	QueueIncidents   = "reports.incidents"
	QueueDeliveries  = "reports.deliveries"
	QueueErrorAlerts = "reports.errors"
	QueueDeadLetter  = "reports.dlq"

	RoutingIncident   = "report.incident"
	RoutingDelivery   = "report.delivery"
	RoutingErrorAlert = "report.error"
)

type EventPublisherRabbitMQ struct {
	conn *amqp.Connection
	ch   *amqp.Channel
	mu   sync.Mutex
}

func NewEventPublisherRabbitMQ(conn *amqp.Connection) (*EventPublisherRabbitMQ, error) {
	ch, err := conn.Channel()
	if err != nil {
		return nil, fmt.Errorf("opening publisher channel: %w", err)
	}
	pub := &EventPublisherRabbitMQ{conn: conn, ch: ch}
	if err := pub.setupTopology(); err != nil {
		_ = ch.Close()
		return nil, fmt.Errorf("setup topology: %w", err)
	}
	return pub, nil
}

func (p *EventPublisherRabbitMQ) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ch != nil {
		_ = p.ch.Close()
	}
}

func (p *EventPublisherRabbitMQ) setupTopology() error {
	if err := p.ch.ExchangeDeclare(ExchangeName, "topic", true, false, false, false, nil); err != nil {
		return err
	}
	if err := p.ch.ExchangeDeclare(DeadletterExchange, "fanout", true, false, false, false, nil); err != nil {
		return err
	}

	if _, err := p.ch.QueueDeclare(QueueDeadLetter, true, false, false, false, nil); err != nil {
		return err
	}
	if err := p.ch.QueueBind(QueueDeadLetter, "", DeadletterExchange, false, nil); err != nil {
		return err
	}

	bindings := []struct {
		queue      string
		routingKey string
	}{
		{QueueIncidents, RoutingIncident},
		{QueueDeliveries, RoutingDelivery},
		{QueueErrorAlerts, RoutingErrorAlert},
	}

	for _, b := range bindings {
		args := amqp.Table{
			"x-dead-letter-exchange": DeadletterExchange,
		}
		if _, err := p.ch.QueueDeclare(b.queue, true, false, false, false, args); err != nil {
			return err
		}
		if err := p.ch.QueueBind(b.queue, b.routingKey, ExchangeName, false, nil); err != nil {
			return err
		}
	}

	return nil
}

func (p *EventPublisherRabbitMQ) PublishReportGenerated(evt *events.ReportGeneratedEvent) error {
	routingKey := RoutingDelivery
	if evt.EventType == events.EventIncidentReport {
		routingKey = RoutingIncident
	}
	body, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("error serializando reporte: %w", err)
	}
	return p.PublishRaw(routingKey, body)
}

func (p *EventPublisherRabbitMQ) PublishErrorAlert(evt *events.ErrorAlertEvent) error {
	body, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("error serializando alerta: %w", err)
	}
	return p.PublishRaw(RoutingErrorAlert, body)
}

func (p *EventPublisherRabbitMQ) PublishRaw(routingKey string, body []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return p.ch.PublishWithContext(
		ctx,
		ExchangeName,
		routingKey,
		false,
		false,
		amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Timestamp:    time.Now(),
			Body:         body,
		},
	)
}

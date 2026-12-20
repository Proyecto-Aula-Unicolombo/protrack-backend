package sqsadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"protrack-backend/internal/app/domain/events"
	awssqs "protrack-backend/internal/app/infrastructure/aws/sqs"
)

const publishTimeout = 10 * time.Second

type EventPublisherSQS struct {
	client *awssqs.Client
	queues awssqs.Queues
}

func NewEventPublisherSQS(client *awssqs.Client, queues awssqs.Queues) (*EventPublisherSQS, error) {
	if client == nil {
		return nil, fmt.Errorf("SQS client is nil")
	}
	if err := queues.Validate(); err != nil {
		return nil, err
	}
	return &EventPublisherSQS{client: client, queues: queues}, nil
}

func (p *EventPublisherSQS) PublishReportGenerated(evt *events.ReportGeneratedEvent) error {
	routingKey := events.EventDeliveryReport
	if evt.EventType == events.EventIncidentReport {
		routingKey = events.EventIncidentReport
	}
	body, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("error serializando reporte: %w", err)
	}
	return p.PublishRaw(routingKey, body)
}

func (p *EventPublisherSQS) PublishErrorAlert(evt *events.ErrorAlertEvent) error {
	body, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("error serializando alerta: %w", err)
	}
	return p.PublishRaw(events.EventErrorAlert, body)
}

func (p *EventPublisherSQS) PublishRaw(routingKey string, body []byte) error {
	queueURL, err := p.queueURLForRoutingKey(routingKey)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if err := p.client.SendMessage(ctx, queueURL, body); err != nil {
		return fmt.Errorf("publish %s to SQS: %w", routingKey, err)
	}
	return nil
}

func (p *EventPublisherSQS) queueURLForRoutingKey(routingKey string) (string, error) {
	switch routingKey {
	case events.EventIncidentReport:
		return p.queues.Incidents, nil
	case events.EventDeliveryReport:
		return p.queues.Deliveries, nil
	case events.EventErrorAlert:
		return p.queues.Errors, nil
	default:
		return "", fmt.Errorf("no SQS queue configured for routing key %q", routingKey)
	}
}

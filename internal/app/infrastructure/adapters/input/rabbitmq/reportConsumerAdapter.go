package rabbitmq

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"protrack-backend/internal/app/domain/events"
	"protrack-backend/internal/app/domain/ports/input"
	"protrack-backend/internal/app/infrastructure/adapters/output"

	amqp "github.com/rabbitmq/amqp091-go"
)

type ReportConsumerRabbitMQ struct {
	conn    *amqp.Connection
	ch      *amqp.Channel
	handler input.ReportEventHandler
}

func NewReportConsumerRabbitMQ(conn *amqp.Connection, handler input.ReportEventHandler) *ReportConsumerRabbitMQ {
	return &ReportConsumerRabbitMQ{
		conn:    conn,
		handler: handler,
	}
}

func (c *ReportConsumerRabbitMQ) Start(ctx context.Context) error {
	ch, err := c.conn.Channel()
	if err != nil {
		return fmt.Errorf("opening consumer channel: %w", err)
	}
	if err := ch.Qos(5, 0, false); err != nil {
		_ = ch.Close()
		return fmt.Errorf("setting consumer QoS: %w", err)
	}
	c.ch = ch

	if err := c.consumeReportQueue(ctx, output.QueueIncidents); err != nil {
		return err
	}
	if err := c.consumeReportQueue(ctx, output.QueueDeliveries); err != nil {
		return err
	}
	if err := c.consumeErrorQueue(ctx, output.QueueErrorAlerts); err != nil {
		return err
	}

	log.Println("[RABBITMQ] Consumers activos (deliveries, incidents, error_alerts) con DLQ")
	return nil
}

func (c *ReportConsumerRabbitMQ) Close() {
	if c.ch != nil {
		_ = c.ch.Close()
	}
}

func (c *ReportConsumerRabbitMQ) consumeReportQueue(ctx context.Context, queueName string) error {
	msgs, err := c.ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", queueName, err)
	}

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-msgs:
				if !ok {
					return
				}
				var evt events.ReportGeneratedEvent
				if err := json.Unmarshal(msg.Body, &evt); err != nil {
					log.Printf("[CONSUMER %s] unmarshal error -> DLQ: %v", queueName, err)
					_ = msg.Nack(false, false)
					continue
				}
				if err := c.handler.HandleReportEvent(&evt); err != nil {
					log.Printf("[CONSUMER %s] handle error -> DLQ: %v", queueName, err)
					_ = msg.Nack(false, false)
					continue
				}
				_ = msg.Ack(false)
			}
		}
	}()

	return nil
}

func (c *ReportConsumerRabbitMQ) consumeErrorQueue(ctx context.Context, queueName string) error {
	msgs, err := c.ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", queueName, err)
	}

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-msgs:
				if !ok {
					return
				}
				var evt events.ErrorAlertEvent
				if err := json.Unmarshal(msg.Body, &evt); err != nil {
					log.Printf("[CONSUMER %s] unmarshal error -> DLQ: %v", queueName, err)
					_ = msg.Nack(false, false)
					continue
				}
				if err := c.handler.HandleErrorAlert(&evt); err != nil {
					log.Printf("[CONSUMER %s] handle error -> DLQ: %v", queueName, err)
					_ = msg.Nack(false, false)
					continue
				}
				_ = msg.Ack(false)
			}
		}
	}()

	return nil
}

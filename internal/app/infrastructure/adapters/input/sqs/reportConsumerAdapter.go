package sqsconsumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"protrack-backend/internal/app/domain/events"
	"protrack-backend/internal/app/domain/ports/input"
	awssqs "protrack-backend/internal/app/infrastructure/aws/sqs"
)

const (
	healthIncidents  int32 = 1 << 0
	healthDeliveries int32 = 1 << 1
	healthErrors     int32 = 1 << 2
	healthAll              = healthIncidents | healthDeliveries | healthErrors
)

type ConsumerSettings struct {
	MaxMessages         int
	WaitTimeSeconds     int
	VisibilityTimeout   int
	ErrorBackoffSeconds int
}

type ReportConsumerSQS struct {
	client   *awssqs.Client
	queues   awssqs.Queues
	handler  input.ReportEventHandler
	settings ConsumerSettings

	mu        sync.Mutex
	cancel    context.CancelFunc
	started   bool
	wg        sync.WaitGroup
	healthMu  sync.Mutex
	healthBit int32
}

func NewReportConsumerSQS(client *awssqs.Client, queues awssqs.Queues, handler input.ReportEventHandler, settings ConsumerSettings) (*ReportConsumerSQS, error) {
	if client == nil {
		return nil, errors.New("SQS client is nil")
	}
	if handler == nil {
		return nil, errors.New("report event handler is nil")
	}
	if err := queues.Validate(); err != nil {
		return nil, err
	}
	if settings.MaxMessages <= 0 {
		settings.MaxMessages = 5
	}
	if settings.MaxMessages > 10 {
		settings.MaxMessages = 10
	}
	if settings.WaitTimeSeconds < 0 {
		settings.WaitTimeSeconds = 0
	}
	if settings.WaitTimeSeconds > 20 {
		settings.WaitTimeSeconds = 20
	}
	if settings.VisibilityTimeout < 0 {
		settings.VisibilityTimeout = 0
	}
	if settings.ErrorBackoffSeconds <= 0 {
		settings.ErrorBackoffSeconds = 3
	}

	return &ReportConsumerSQS{
		client:   client,
		queues:   queues,
		handler:  handler,
		settings: settings,
	}, nil
}

func (c *ReportConsumerSQS) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return errors.New("SQS consumer already started")
	}
	c.mu.Unlock()

	checkCtx, cancelCheck := context.WithTimeout(ctx, 10*time.Second)
	err := c.client.CheckQueues(checkCtx, c.queues.All())
	cancelCheck()
	if err != nil {
		return fmt.Errorf("validating SQS queues: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		cancel()
		return errors.New("SQS consumer already started")
	}
	c.started = true
	c.cancel = cancel
	c.mu.Unlock()
	c.setAllHealth(true)

	queues := []struct {
		name string
		url  string
		bit  int32
		kind string
	}{
		{name: "incidents", url: c.queues.Incidents, bit: healthIncidents, kind: "report"},
		{name: "deliveries", url: c.queues.Deliveries, bit: healthDeliveries, kind: "report"},
		{name: "errors", url: c.queues.Errors, bit: healthErrors, kind: "error"},
	}

	for _, queue := range queues {
		c.wg.Add(1)
		go c.consumeLoop(runCtx, queue.name, queue.url, queue.bit, queue.kind)
	}

	log.Println("[SQS] Consumers activos (deliveries, incidents, error_alerts); DLQ delegada a redrive policy")
	return nil
}

func (c *ReportConsumerSQS) Close() {
	c.mu.Lock()
	cancel := c.cancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

func (c *ReportConsumerSQS) Healthy() bool {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	return c.healthBit == healthAll
}

func (c *ReportConsumerSQS) consumeLoop(ctx context.Context, name, queueURL string, healthBit int32, kind string) {
	defer c.wg.Done()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		receiveTimeout := time.Duration(c.settings.WaitTimeSeconds+15) * time.Second
		receiveCtx, cancelReceive := context.WithTimeout(ctx, receiveTimeout)
		messages, err := c.client.ReceiveMessage(
			receiveCtx,
			queueURL,
			c.settings.MaxMessages,
			c.settings.WaitTimeSeconds,
			c.settings.VisibilityTimeout,
		)
		cancelReceive()

		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return
			}
			c.setHealth(healthBit, false)
			log.Printf("[SQS CONSUMER %s] receive error: %v", name, err)
			if !sleepOrDone(ctx, time.Duration(c.settings.ErrorBackoffSeconds)*time.Second) {
				return
			}
			continue
		}

		c.setHealth(healthBit, true)
		for _, msg := range messages {
			c.processMessage(queueURL, name, kind, msg)
		}
	}
}

func (c *ReportConsumerSQS) processMessage(queueURL, name, kind string, msg awssqs.Message) {
	if err := c.handleMessage(kind, []byte(msg.Body)); err != nil {
		log.Printf("[SQS CONSUMER %s] mensaje %s no procesado; se mantendrá para reintento/DLQ: %v", name, msg.MessageID, err)
		return
	}

	deleteCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := c.client.DeleteMessage(deleteCtx, queueURL, msg.ReceiptHandle)
	cancel()
	if err != nil {
		log.Printf("[SQS CONSUMER %s] mensaje %s procesado pero no eliminado: %v", name, msg.MessageID, err)
	}
}

func (c *ReportConsumerSQS) handleMessage(kind string, body []byte) error {
	if kind == "error" {
		var evt events.ErrorAlertEvent
		if err := json.Unmarshal(body, &evt); err != nil {
			return fmt.Errorf("unmarshal ErrorAlertEvent: %w", err)
		}
		return c.handler.HandleErrorAlert(&evt)
	}

	var evt events.ReportGeneratedEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return fmt.Errorf("unmarshal ReportGeneratedEvent: %w", err)
	}
	return c.handler.HandleReportEvent(&evt)
}

func (c *ReportConsumerSQS) setAllHealth(healthy bool) {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	if healthy {
		c.healthBit = healthAll
		return
	}
	c.healthBit = 0
}

func (c *ReportConsumerSQS) setHealth(bit int32, healthy bool) {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	if healthy {
		c.healthBit |= bit
		return
	}
	c.healthBit &^= bit
}

func sleepOrDone(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

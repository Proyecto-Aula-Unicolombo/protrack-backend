package sqs

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"protrack-backend/internal/app/infrastructure/aws/sigv4"
)

const apiVersion = "2012-11-05"

type Client struct {
	region      string
	credentials sigv4.Credentials
	httpClient  *http.Client
}

type Message struct {
	MessageID     string
	ReceiptHandle string
	Body          string
}

type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("SQS %s: %s (status %d, request %s)", e.Code, e.Message, e.StatusCode, e.RequestID)
	}
	return fmt.Sprintf("SQS request failed with status %d", e.StatusCode)
}

func NewClient(region, accessKey, secretKey, sessionToken string) (*Client, error) {
	if strings.TrimSpace(region) == "" {
		return nil, errors.New("SQS region is required")
	}
	if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return nil, errors.New("SQS credentials are required")
	}
	return &Client{
		region: strings.TrimSpace(region),
		credentials: sigv4.Credentials{
			AccessKey:    strings.TrimSpace(accessKey),
			SecretKey:    strings.TrimSpace(secretKey),
			SessionToken: strings.TrimSpace(sessionToken),
		},
		httpClient: &http.Client{},
	}, nil
}

func (c *Client) SendMessage(ctx context.Context, queueURL string, body []byte) error {
	if len(body) == 0 {
		return errors.New("SQS message body is empty")
	}
	if len(body) > 1024*1024 {
		return fmt.Errorf("SQS message body exceeds 1 MiB: %d bytes", len(body))
	}

	form := sqsForm(queueURL, "SendMessage")
	form.Set("MessageBody", string(body))
	_, err := c.post(ctx, queueURL, form)
	return err
}

func (c *Client) ReceiveMessage(ctx context.Context, queueURL string, maxMessages, waitTimeSeconds, visibilityTimeout int) ([]Message, error) {
	if maxMessages < 1 {
		maxMessages = 1
	}
	if maxMessages > 10 {
		maxMessages = 10
	}
	if waitTimeSeconds < 0 {
		waitTimeSeconds = 0
	}
	if waitTimeSeconds > 20 {
		waitTimeSeconds = 20
	}
	if visibilityTimeout < 0 {
		visibilityTimeout = 0
	}

	form := sqsForm(queueURL, "ReceiveMessage")
	form.Set("MaxNumberOfMessages", fmt.Sprintf("%d", maxMessages))
	form.Set("WaitTimeSeconds", fmt.Sprintf("%d", waitTimeSeconds))
	if visibilityTimeout > 0 {
		form.Set("VisibilityTimeout", fmt.Sprintf("%d", visibilityTimeout))
	}

	responseBody, err := c.post(ctx, queueURL, form)
	if err != nil {
		return nil, err
	}

	var response struct {
		Result struct {
			Messages []struct {
				MessageID     string `xml:"MessageId"`
				ReceiptHandle string `xml:"ReceiptHandle"`
				Body          string `xml:"Body"`
			} `xml:"Message"`
		} `xml:"ReceiveMessageResult"`
	}
	if err := xml.Unmarshal(responseBody, &response); err != nil {
		return nil, fmt.Errorf("decoding ReceiveMessage response: %w", err)
	}

	messages := make([]Message, 0, len(response.Result.Messages))
	for _, msg := range response.Result.Messages {
		messages = append(messages, Message{
			MessageID:     msg.MessageID,
			ReceiptHandle: msg.ReceiptHandle,
			Body:          msg.Body,
		})
	}
	return messages, nil
}

func (c *Client) DeleteMessage(ctx context.Context, queueURL, receiptHandle string) error {
	if strings.TrimSpace(receiptHandle) == "" {
		return errors.New("SQS receipt handle is empty")
	}
	form := sqsForm(queueURL, "DeleteMessage")
	form.Set("ReceiptHandle", receiptHandle)
	_, err := c.post(ctx, queueURL, form)
	return err
}

func (c *Client) CheckQueue(ctx context.Context, queueURL string) error {
	form := sqsForm(queueURL, "GetQueueAttributes")
	form.Set("AttributeName.1", "QueueArn")
	_, err := c.post(ctx, queueURL, form)
	return err
}

func (c *Client) CheckQueues(ctx context.Context, queueURLs []string) error {
	for _, queueURL := range queueURLs {
		if err := c.CheckQueue(ctx, queueURL); err != nil {
			return fmt.Errorf("check queue %s: %w", queueURL, err)
		}
	}
	return nil
}

func sqsForm(queueURL, action string) url.Values {
	form := url.Values{}
	form.Set("Action", action)
	form.Set("Version", apiVersion)
	form.Set("QueueUrl", queueURL)
	return form
}

func (c *Client) post(ctx context.Context, queueURL string, form url.Values) ([]byte, error) {
	parsedURL, err := url.Parse(queueURL)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return nil, fmt.Errorf("invalid SQS queue URL %q", queueURL)
	}

	body := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, queueURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("building SQS request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	if err := sigv4.SignRequest(req, body, c.region, "sqs", c.credentials, time.Time{}); err != nil {
		return nil, fmt.Errorf("signing SQS request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SQS %s request: %w", form.Get("Action"), err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("reading SQS response: %w", err)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return responseBody, nil
	}
	return nil, parseAPIError(resp.StatusCode, responseBody)
}

func parseAPIError(statusCode int, body []byte) error {
	var errorResponse struct {
		Error struct {
			Type    string `xml:"Type"`
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Error"`
		RequestID string `xml:"RequestId"`
	}
	if err := xml.Unmarshal(body, &errorResponse); err == nil && errorResponse.Error.Code != "" {
		return &APIError{
			StatusCode: statusCode,
			Code:       errorResponse.Error.Code,
			Message:    errorResponse.Error.Message,
			RequestID:  errorResponse.RequestID,
		}
	}

	plain := strings.TrimSpace(string(body))
	if len(plain) > 300 {
		plain = plain[:300] + "..."
	}
	return &APIError{StatusCode: statusCode, Message: plain}
}

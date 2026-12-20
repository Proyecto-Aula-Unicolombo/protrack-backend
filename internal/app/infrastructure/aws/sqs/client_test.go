package sqs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestQueuesValidate(t *testing.T) {
	valid := Queues{
		Incidents:  "https://sqs.us-east-2.amazonaws.com/123/inc",
		Deliveries: "https://sqs.us-east-2.amazonaws.com/123/del",
		Errors:     "https://sqs.us-east-2.amazonaws.com/123/err",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid queues, got %v", err)
	}
	if len(valid.All()) != 3 {
		t.Fatalf("expected 3 queue URLs, got %d", len(valid.All()))
	}

	if err := (Queues{Incidents: valid.Incidents}).Validate(); err == nil {
		t.Fatal("expected error for missing queues")
	}
	if err := (Queues{Incidents: "://bad", Deliveries: valid.Deliveries, Errors: valid.Errors}).Validate(); err == nil {
		t.Fatal("expected error for invalid queue URL")
	}
}

func TestClientNewValidation(t *testing.T) {
	if _, err := NewClient("", "k", "s", ""); err == nil {
		t.Fatal("expected error for missing region")
	}
	if _, err := NewClient("us-east-2", "", "s", ""); err == nil {
		t.Fatal("expected error for missing access key")
	}
	if _, err := NewClient("us-east-2", "k", "", ""); err == nil {
		t.Fatal("expected error for missing secret key")
	}
}

func TestClientSendReceiveDeleteAndCheckQueue(t *testing.T) {
	var captured []struct {
		path    string
		auth    string
		amzDate string
		token   string
		ct      string
		form    url.Values
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		captured = append(captured, struct {
			path    string
			auth    string
			amzDate string
			token   string
			ct      string
			form    url.Values
		}{
			path:    r.URL.Path,
			auth:    r.Header.Get("Authorization"),
			amzDate: r.Header.Get("X-Amz-Date"),
			token:   r.Header.Get("X-Amz-Security-Token"),
			ct:      r.Header.Get("Content-Type"),
			form:    form,
		})

		w.Header().Set("Content-Type", "application/xml")
		switch form.Get("Action") {
		case "SendMessage":
			_, _ = w.Write([]byte(`<SendMessageResponse><SendMessageResult><MessageId>msg-1</MessageId></SendMessageResult></SendMessageResponse>`))
		case "ReceiveMessage":
			_, _ = w.Write([]byte(`<ReceiveMessageResponse><ReceiveMessageResult>
				<Message><MessageId>m1</MessageId><ReceiptHandle>rh-1</ReceiptHandle><Body>{"ok":true}</Body></Message>
				<Message><MessageId>m2</MessageId><ReceiptHandle>rh-2</ReceiptHandle><Body>{"ok":false}</Body></Message>
			</ReceiveMessageResult></ReceiveMessageResponse>`))
		case "DeleteMessage":
			_, _ = w.Write([]byte(`<DeleteMessageResponse/>`))
		case "GetQueueAttributes":
			_, _ = w.Write([]byte(`<GetQueueAttributesResponse><GetQueueAttributesResult><Attribute><Name>QueueArn</Name><Value>arn:aws:sqs:us-east-2:123:q</Value></Attribute></GetQueueAttributesResult></GetQueueAttributesResponse>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	queueURL := srv.URL + "/123456789012/protrack-reports-deliveries"
	client, err := NewClient("us-east-2", "AKIAKEY", "SECRETKEY", "TOK")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx := context.Background()
	if err := client.SendMessage(ctx, queueURL, []byte(`{"package_id":42}`)); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	msgs, err := client.ReceiveMessage(ctx, queueURL, 50, 25, 0)
	if err != nil {
		t.Fatalf("ReceiveMessage (default visibility): %v", err)
	}
	if len(msgs) != 2 || msgs[0].MessageID != "m1" || msgs[1].ReceiptHandle != "rh-2" {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
	if _, err := client.ReceiveMessage(ctx, queueURL, 0, -5, 45); err != nil {
		t.Fatalf("ReceiveMessage (explicit visibility): %v", err)
	}
	if err := client.DeleteMessage(ctx, queueURL, "rh-1"); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	if err := client.CheckQueues(ctx, []string{queueURL}); err != nil {
		t.Fatalf("CheckQueues: %v", err)
	}

	if len(captured) != 5 {
		t.Fatalf("expected 5 requests, got %d", len(captured))
	}
	for i, req := range captured {
		if req.path != "/123456789012/protrack-reports-deliveries" {
			t.Fatalf("req %d path = %q", i, req.path)
		}
		if !strings.HasPrefix(req.auth, "AWS4-HMAC-SHA256 Credential=AKIAKEY/") || !strings.Contains(req.auth, "/us-east-2/sqs/aws4_request") {
			t.Fatalf("req %d invalid Authorization: %q", i, req.auth)
		}
		if req.amzDate == "" || req.token != "TOK" || req.ct != "application/x-www-form-urlencoded" {
			t.Fatalf("req %d missing headers: date=%q token=%q ct=%q", i, req.amzDate, req.token, req.ct)
		}
		if req.form.Get("Version") != "2012-11-05" || req.form.Get("QueueUrl") != queueURL {
			t.Fatalf("req %d unexpected common form params: %v", i, req.form)
		}
	}

	// SendMessage body
	if captured[0].form.Get("Action") != "SendMessage" || captured[0].form.Get("MessageBody") != `{"package_id":42}` {
		t.Fatalf("SendMessage form = %v", captured[0].form)
	}
	// ReceiveMessage clamping and VisibilityTimeout omitted when 0
	if captured[1].form.Get("MaxNumberOfMessages") != "10" || captured[1].form.Get("WaitTimeSeconds") != "20" {
		t.Fatalf("ReceiveMessage clamp form = %v", captured[1].form)
	}
	if _, hasVT := captured[1].form["VisibilityTimeout"]; hasVT {
		t.Fatalf("expected VisibilityTimeout omitted when 0, got %v", captured[1].form)
	}
	if captured[2].form.Get("MaxNumberOfMessages") != "1" || captured[2].form.Get("WaitTimeSeconds") != "0" || captured[2].form.Get("VisibilityTimeout") != "45" {
		t.Fatalf("ReceiveMessage explicit form = %v", captured[2].form)
	}
	// DeleteMessage
	if captured[3].form.Get("Action") != "DeleteMessage" || captured[3].form.Get("ReceiptHandle") != "rh-1" {
		t.Fatalf("DeleteMessage form = %v", captured[3].form)
	}
	// GetQueueAttributes
	if captured[4].form.Get("Action") != "GetQueueAttributes" || captured[4].form.Get("AttributeName.1") != "QueueArn" {
		t.Fatalf("GetQueueAttributes form = %v", captured[4].form)
	}
}

func TestClientValidationAndAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<ErrorResponse><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>No permission</Message></Error><RequestId>req-123</RequestId></ErrorResponse>`))
	}))
	defer srv.Close()

	client, _ := NewClient("us-east-2", "AKIA", "SECRET", "")
	ctx := context.Background()

	if err := client.SendMessage(ctx, srv.URL+"/q", nil); err == nil {
		t.Fatal("expected error for empty body")
	}
	if err := client.SendMessage(ctx, srv.URL+"/q", bytes.Repeat([]byte("a"), 1024*1024+1)); err == nil {
		t.Fatal("expected error for oversized body")
	}
	if err := client.DeleteMessage(ctx, srv.URL+"/q", "  "); err == nil {
		t.Fatal("expected error for empty receipt handle")
	}

	err := client.CheckQueue(ctx, srv.URL+"/q")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %T: %v", err, err)
	}
	if apiErr.StatusCode != 403 || apiErr.Code != "AccessDenied" || apiErr.Message != "No permission" || apiErr.RequestID != "req-123" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
}

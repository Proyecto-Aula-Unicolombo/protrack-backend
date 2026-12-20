package config

import "testing"

func TestLoadQueueConfigDefaultsAndFallback(t *testing.T) {
	for _, key := range []string{
		"QUEUE_PROVIDER",
		"SQS_REGION",
		"SQS_ACCESS_KEY",
		"SQS_SECRET_KEY",
		"SQS_SESSION_TOKEN",
		"SQS_QUEUE_INCIDENTS_URL",
		"SQS_QUEUE_DELIVERIES_URL",
		"SQS_QUEUE_ERRORS_URL",
		"SQS_VISIBILITY_TIMEOUT",
		"SQS_WAIT_TIME_SECONDS",
		"SQS_MAX_MESSAGES",
		"SQS_ERROR_BACKOFF_SECONDS",
		"S3_ACCESS_KEY",
		"S3_SECRET_KEY",
		"APP_ENV",
	} {
		t.Setenv(key, "")
	}

	cfg := Load()
	if cfg.QueueProvider != "rabbitmq" {
		t.Fatalf("QueueProvider = %q, want rabbitmq", cfg.QueueProvider)
	}
	if cfg.SQS.Region != "us-east-1" || cfg.SQS.VisibilityTimeout != 30 || cfg.SQS.WaitTimeSeconds != 20 || cfg.SQS.MaxMessages != 5 || cfg.SQS.ErrorBackoffSeconds != 3 {
		t.Fatalf("unexpected SQS defaults: %+v", cfg.SQS)
	}
	if cfg.SQS.AccessKey != "" || cfg.SQS.SecretKey != "" {
		t.Fatalf("SQS creds must not fall back to dev MinIO defaults, got key=%q secretLen=%d", cfg.SQS.AccessKey, len(cfg.SQS.SecretKey))
	}

	// Reuses S3 credentials when SQS credentials are omitted
	t.Setenv("QUEUE_PROVIDER", "  SQS ")
	t.Setenv("S3_ACCESS_KEY", "s3-ak")
	t.Setenv("S3_SECRET_KEY", "s3-sk")
	cfg = Load()
	if cfg.QueueProvider != "sqs" {
		t.Fatalf("QueueProvider = %q, want sqs", cfg.QueueProvider)
	}
	if cfg.SQS.AccessKey != "s3-ak" || cfg.SQS.SecretKey != "s3-sk" {
		t.Fatalf("expected SQS to reuse S3 creds, got %q / %q", cfg.SQS.AccessKey, cfg.SQS.SecretKey)
	}

	// Explicit SQS credentials override S3 credentials
	t.Setenv("SQS_ACCESS_KEY", "sqs-ak")
	t.Setenv("SQS_SECRET_KEY", "sqs-sk")
	t.Setenv("SQS_SESSION_TOKEN", "sqs-tok")
	t.Setenv("SQS_VISIBILITY_TIMEOUT", "45")
	t.Setenv("SQS_WAIT_TIME_SECONDS", "15")
	t.Setenv("SQS_MAX_MESSAGES", "8")
	t.Setenv("SQS_ERROR_BACKOFF_SECONDS", "7")
	cfg = Load()
	if cfg.SQS.AccessKey != "sqs-ak" || cfg.SQS.SecretKey != "sqs-sk" || cfg.SQS.SessionToken != "sqs-tok" {
		t.Fatalf("unexpected explicit SQS creds: %+v", cfg.SQS)
	}
	if cfg.SQS.VisibilityTimeout != 45 || cfg.SQS.WaitTimeSeconds != 15 || cfg.SQS.MaxMessages != 8 || cfg.SQS.ErrorBackoffSeconds != 7 {
		t.Fatalf("unexpected SQS tuning: %+v", cfg.SQS)
	}
}

package sigv4

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSignRequestOfficialAWSVector(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.amazonaws.com/", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	signingTime := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	creds := Credentials{
		AccessKey: "AKIDEXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
	}

	if err := SignRequest(req, nil, "us-east-1", "service", creds, signingTime); err != nil {
		t.Fatalf("SignRequest failed: %v", err)
	}

	wantDate := "20150830T123600Z"
	if got := req.Header.Get("X-Amz-Date"); got != wantDate {
		t.Fatalf("X-Amz-Date = %q, want %q", got, wantDate)
	}

	wantAuth := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != wantAuth {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got, wantAuth)
	}
}

func TestSignRequestPostQuerySessionTokenAndHostOverride(t *testing.T) {
	payload := []byte("Action=SendMessage&MessageBody=hola&Version=2012-11-05")
	req, err := http.NewRequest(
		http.MethodPost,
		"https://sqs.us-east-2.amazonaws.com/123456789012/my-queue?b=2&a=hello%20world",
		strings.NewReader(string(payload)),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = "custom.example.com"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	signingTime := time.Date(2026, 12, 20, 10, 15, 30, 0, time.UTC)
	creds := Credentials{
		AccessKey:    "AKIAIOSFODNN7EXAMPLE",
		SecretKey:    "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		SessionToken: "session-token-value",
	}

	if err := SignRequest(req, payload, "us-east-2", "sqs", creds, signingTime); err != nil {
		t.Fatalf("SignRequest failed: %v", err)
	}

	if got := req.Header.Get("X-Amz-Security-Token"); got != "session-token-value" {
		t.Fatalf("X-Amz-Security-Token = %q", got)
	}

	payloadSum := sha256.Sum256(payload)
	canonicalRequest := strings.Join([]string{
		"POST",
		"/123456789012/my-queue",
		"a=hello%20world&b=2",
		"content-type:application/x-www-form-urlencoded\n" +
			"host:custom.example.com\n" +
			"x-amz-date:20261220T101530Z\n" +
			"x-amz-security-token:session-token-value\n",
		"content-type;host;x-amz-date;x-amz-security-token",
		hex.EncodeToString(payloadSum[:]),
	}, "\n")
	crSum := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		"20261220T101530Z",
		"20261220/us-east-2/sqs/aws4_request",
		hex.EncodeToString(crSum[:]),
	}, "\n")

	hmacBin := func(key []byte, data string) []byte {
		h := hmac.New(sha256.New, key)
		_, _ = h.Write([]byte(data))
		return h.Sum(nil)
	}
	k := hmacBin(hmacBin(hmacBin(hmacBin([]byte("AWS4"+creds.SecretKey), "20261220"), "us-east-2"), "sqs"), "aws4_request")
	wantSig := hex.EncodeToString(hmacBin(k, stringToSign))
	wantAuth := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20261220/us-east-2/sqs/aws4_request, SignedHeaders=content-type;host;x-amz-date;x-amz-security-token, Signature=" + wantSig

	if got := req.Header.Get("Authorization"); got != wantAuth {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got, wantAuth)
	}
}

func TestSignRequestValidation(t *testing.T) {
	creds := Credentials{AccessKey: "AKIA", SecretKey: "SECRET"}
	req, _ := http.NewRequest(http.MethodPost, "https://sqs.us-east-1.amazonaws.com/1/q", nil)

	cases := []struct {
		name    string
		req     *http.Request
		region  string
		service string
		creds   Credentials
	}{
		{"nil request", nil, "us-east-1", "sqs", creds},
		{"missing access key", req, "us-east-1", "sqs", Credentials{SecretKey: "SECRET"}},
		{"missing secret key", req, "us-east-1", "sqs", Credentials{AccessKey: "AKIA"}},
		{"missing region", req, " ", "sqs", creds},
		{"missing service", req, "us-east-1", "", creds},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SignRequest(tc.req, nil, tc.region, tc.service, tc.creds, time.Now()); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

package sigv4

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type Credentials struct {
	AccessKey    string
	SecretKey    string
	SessionToken string
}

func SignRequest(req *http.Request, payload []byte, region, service string, creds Credentials, signingTime time.Time) error {
	if req == nil {
		return errors.New("request is nil")
	}
	if strings.TrimSpace(creds.AccessKey) == "" || strings.TrimSpace(creds.SecretKey) == "" {
		return errors.New("AWS credentials are required")
	}
	if strings.TrimSpace(region) == "" {
		return errors.New("AWS region is required")
	}
	if strings.TrimSpace(service) == "" {
		return errors.New("AWS service is required")
	}

	if signingTime.IsZero() {
		signingTime = time.Now().UTC()
	} else {
		signingTime = signingTime.UTC()
	}

	amzDate := signingTime.Format("20060102T150405Z")
	dateStamp := signingTime.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}

	payloadSum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(payloadSum[:])

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headerValues := map[string][]string{
		"host": {host},
	}
	for name, values := range req.Header {
		lowerName := strings.ToLower(name)
		if lowerName == "host" {
			headerValues["host"] = values
			continue
		}
		if lowerName != "content-type" && !strings.HasPrefix(lowerName, "x-amz-") {
			continue
		}
		canonicalValues := make([]string, 0, len(values))
		for _, value := range values {
			canonicalValues = append(canonicalValues, trimHeaderValue(value))
		}
		headerValues[lowerName] = canonicalValues
	}
	if len(headerValues["host"]) == 0 || headerValues["host"][0] == "" {
		return errors.New("request host is required")
	}

	signedHeaderNames := make([]string, 0, len(headerValues))
	for name := range headerValues {
		signedHeaderNames = append(signedHeaderNames, name)
	}
	sort.Strings(signedHeaderNames)

	var canonicalHeaders strings.Builder
	for _, name := range signedHeaderNames {
		values := append([]string(nil), headerValues[name]...)
		sort.Strings(values)
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.Join(values, ","))
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(signedHeaderNames, ";")

	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQueryString(req.URL.Query()),
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	canonicalRequestSum := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(canonicalRequestSum[:]),
	}, "\n")

	signingKey := deriveSigningKey(creds.SecretKey, dateStamp, region, service)
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		creds.AccessKey,
		credentialScope,
		signedHeaders,
		signature,
	))
	return nil
}

func deriveSigningKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(data))
	return h.Sum(nil)
}

func trimHeaderValue(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func canonicalQueryString(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0)
	for _, key := range keys {
		vals := append([]string(nil), values[key]...)
		sort.Strings(vals)
		for _, value := range vals {
			parts = append(parts, awsPercentEncode(key)+"="+awsPercentEncode(value))
		}
	}
	return strings.Join(parts, "&")
}

func awsPercentEncode(value string) string {
	const upperHex = "0123456789ABCDEF"
	var encoded strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-' || b == '.' || b == '_' || b == '~' {
			encoded.WriteByte(b)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(upperHex[b>>4])
		encoded.WriteByte(upperHex[b&0x0f])
	}
	return encoded.String()
}

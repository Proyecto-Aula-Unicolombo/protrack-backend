package storage

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const defaultCloudFrontExpiration = 5 * time.Minute

var cloudFrontBase64Replacer = strings.NewReplacer("+", "-", "=", "_", "/", "~")

type CloudFrontSigner struct {
	host       string
	keyPairID  string
	privateKey *rsa.PrivateKey
	expiration time.Duration
	now        func() time.Time
}

func NewCloudFrontSigner(publicURL, keyPairID, privateKeyBase64 string, expirationSeconds int) (*CloudFrontSigner, error) {
	keyPairID = strings.TrimSpace(keyPairID)
	privateKeyBase64 = strings.TrimSpace(privateKeyBase64)
	if keyPairID == "" || privateKeyBase64 == "" {
		return nil, errors.New("cloudfront key pair ID and private key are required")
	}

	parsedBase, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || parsedBase.Scheme == "" || parsedBase.Host == "" {
		return nil, fmt.Errorf("invalid CloudFront public URL %q", publicURL)
	}

	privKey, err := parseRSAPrivateKey(privateKeyBase64)
	if err != nil {
		return nil, fmt.Errorf("parse CloudFront private key: %w", err)
	}

	expiration := defaultCloudFrontExpiration
	if expirationSeconds > 0 {
		expiration = time.Duration(expirationSeconds) * time.Second
	}

	return &CloudFrontSigner{
		host:       strings.ToLower(parsedBase.Host),
		keyPairID:  keyPairID,
		privateKey: privKey,
		expiration: expiration,
		now:        time.Now,
	}, nil
}

func (s *CloudFrontSigner) matchesHost(rawURL string) (*url.URL, bool) {
	if s == nil || rawURL == "" {
		return nil, false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, false
	}
	if !strings.EqualFold(parsed.Host, s.host) {
		return nil, false
	}
	return parsed, true
}

func (s *CloudFrontSigner) StripSignature(rawURL string) string {
	parsed, ok := s.matchesHost(rawURL)
	if !ok {
		return rawURL
	}
	q := parsed.Query()
	if !q.Has("Expires") && !q.Has("Signature") && !q.Has("Key-Pair-Id") && !q.Has("Policy") {
		return rawURL
	}
	q.Del("Expires")
	q.Del("Signature")
	q.Del("Key-Pair-Id")
	q.Del("Policy")
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

func (s *CloudFrontSigner) SignURL(rawURL string) (string, error) {
	cleanURL := s.StripSignature(rawURL)
	parsed, ok := s.matchesHost(cleanURL)
	if !ok {
		return rawURL, nil
	}

	expiresAt := s.now().UTC().Add(s.expiration).Unix()
	policy, err := json.Marshal(struct {
		Statement []struct {
			Resource  string `json:"Resource"`
			Condition struct {
				DateLessThan struct {
					EpochTime int64 `json:"AWS:EpochTime"`
				} `json:"DateLessThan"`
			} `json:"Condition"`
		} `json:"Statement"`
	}{
		Statement: []struct {
			Resource  string `json:"Resource"`
			Condition struct {
				DateLessThan struct {
					EpochTime int64 `json:"AWS:EpochTime"`
				} `json:"DateLessThan"`
			} `json:"Condition"`
		}{
			{
				Resource: parsed.String(),
				Condition: struct {
					DateLessThan struct {
						EpochTime int64 `json:"AWS:EpochTime"`
					} `json:"DateLessThan"`
				}{
					DateLessThan: struct {
						EpochTime int64 `json:"AWS:EpochTime"`
					}{
						EpochTime: expiresAt,
					},
				},
			},
		},
	})
	if err != nil {
		return "", fmt.Errorf("marshal CloudFront policy: %w", err)
	}

	sum := sha1.Sum(policy)
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.privateKey, crypto.SHA1, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign CloudFront policy: %w", err)
	}
	encodedSig := cloudFrontBase64Replacer.Replace(base64.StdEncoding.EncodeToString(sig))

	sep := "?"
	if parsed.RawQuery != "" {
		sep = "&"
	}
	return fmt.Sprintf("%s%sExpires=%d&Signature=%s&Key-Pair-Id=%s",
		parsed.String(), sep, expiresAt, encodedSig, s.keyPairID), nil
}

func parseRSAPrivateKey(input string) (*rsa.PrivateKey, error) {
	raw := []byte(input)
	if !strings.Contains(input, "BEGIN ") {
		decoded, err := base64.StdEncoding.DecodeString(input)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(input)
			if err != nil {
				return nil, fmt.Errorf("invalid base64 private key: %w", err)
			}
		}
		raw = decoded
	}

	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid PEM block")
	}

	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("expected RSA private key, got %T", key)
		}
		return rsaKey, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

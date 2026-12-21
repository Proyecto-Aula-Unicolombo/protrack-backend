package storage

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"protrack-backend/internal/app/infrastructure/config"
)

type StoredObject struct {
	Key         string `json:"key"`
	URL         string `json:"url"`
	SHA256Hash  string `json:"sha256_hash"`
	ContentType string `json:"content_type"`
	SizeBytes   int    `json:"size_bytes"`
}

type StorageService struct {
	cfg        config.StorageConfig
	httpClient *http.Client
	cfSigner   *CloudFrontSigner
}

func NewStorageService(cfg config.StorageConfig) *StorageService {
	svc := &StorageService{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
	if cfg.LocalDir == "" {
		svc.cfg.LocalDir = "./uploads"
	}
	_ = os.MkdirAll(svc.cfg.LocalDir, 0o755)
	if strings.TrimSpace(cfg.CloudFrontKeyPairID) != "" || strings.TrimSpace(cfg.CloudFrontPrivateKeyBase64) != "" {
		signer, err := NewCloudFrontSigner(
			cfg.PublicURL,
			cfg.CloudFrontKeyPairID,
			cfg.CloudFrontPrivateKeyBase64,
			cfg.CloudFrontExpirationSeconds,
		)
		if err != nil {
			log.Printf("[STORAGE] ERROR configurando CloudFront signer: %v", err)
		} else {
			svc.cfSigner = signer
			log.Printf("[STORAGE] CloudFront signed URLs habilitado (exp=%ds)", cfg.CloudFrontExpirationSeconds)
		}
	}
	if strings.EqualFold(cfg.Provider, "s3") {
		_ = svc.ensureBucket()
	}
	return svc
}

func (s *StorageService) CloudFrontEnabled() bool {
	return s != nil && s.cfSigner != nil
}

func (s *StorageService) SignURL(raw string) string {
	if s == nil || s.cfSigner == nil || strings.TrimSpace(raw) == "" {
		return raw
	}
	signed, err := s.cfSigner.SignURL(raw)
	if err != nil {
		log.Printf("[STORAGE] ERROR firmando URL CloudFront: %v", err)
		return raw
	}
	return signed
}

func (s *StorageService) SignURLPtr(raw *string) *string {
	if raw == nil || *raw == "" {
		return raw
	}
	signed := s.SignURL(*raw)
	return &signed
}

// SaveMediaForTenant prefixes object keys with tenants/{tenantID}/{folder}/... for strict storage isolation.
func (s *StorageService) SaveMediaForTenant(tenantID uint, raw string, folder string) (*StoredObject, error) {
	cleanFolder := strings.Trim(folder, "/")
	if cleanFolder == "" {
		cleanFolder = "general"
	}
	if tenantID > 0 {
		cleanFolder = fmt.Sprintf("tenants/%d/%s", tenantID, cleanFolder)
	}
	return s.SaveMedia(raw, cleanFolder)
}

// SaveBytesForTenant stores raw bytes isolated under tenants/{tenantID}/{folder}/...
func (s *StorageService) SaveBytesForTenant(tenantID uint, data []byte, folder, ext, contentType string) (*StoredObject, error) {
	cleanFolder := strings.Trim(folder, "/")
	if cleanFolder == "" {
		cleanFolder = "general"
	}
	if tenantID > 0 {
		cleanFolder = fmt.Sprintf("tenants/%d/%s", tenantID, cleanFolder)
	}
	return s.SaveBytes(data, cleanFolder, ext, contentType)
}

// SaveMedia accepts either an existing http(s)/relative URL (returns as-is with hash of URL)
// or a raw/data-URI base64 payload, persists it to MinIO/S3 (or local disk), and returns URL + SHA-256 hash.
func (s *StorageService) SaveMedia(raw string, folder string) (*StoredObject, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty media payload")
	}

	// Already a stored URL/path
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "/uploads/") {
		if s.cfSigner != nil {
			trimmed = s.cfSigner.StripSignature(trimmed)
		}
		sum := sha256.Sum256([]byte(trimmed))
		return &StoredObject{
			Key:         trimmed,
			URL:         trimmed,
			SHA256Hash:  hex.EncodeToString(sum[:]),
			ContentType: "application/octet-stream",
		}, nil
	}

	contentType := "image/jpeg"
	ext := ".jpg"
	payload := trimmed

	if strings.HasPrefix(trimmed, "data:") {
		parts := strings.SplitN(trimmed, ",", 2)
		if len(parts) != 2 {
			return nil, errors.New("invalid data URI")
		}
		meta := strings.ToLower(parts[0])
		payload = parts[1]
		switch {
		case strings.Contains(meta, "image/png"):
			contentType = "image/png"
			ext = ".png"
		case strings.Contains(meta, "image/webp"):
			contentType = "image/webp"
			ext = ".webp"
		case strings.Contains(meta, "application/pdf"):
			contentType = "application/pdf"
			ext = ".pdf"
		default:
			contentType = "image/jpeg"
			ext = ".jpg"
		}
	}

	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		// Try RawStdEncoding as fallback
		decoded, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return nil, fmt.Errorf("invalid base64 media: %w", err)
		}
	}

	if len(decoded) == 0 {
		return nil, errors.New("decoded media is empty")
	}
	if len(decoded) > 15*1024*1024 {
		return nil, errors.New("media exceeds maximum size of 15MB")
	}

	return s.SaveBytes(decoded, folder, ext, contentType)
}

func (s *StorageService) SaveBytes(data []byte, folder, ext, contentType string) (*StoredObject, error) {
	if len(data) == 0 {
		return nil, errors.New("empty file bytes")
	}
	if ext == "" {
		ext = ".bin"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}

	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	cleanFolder := strings.Trim(folder, "/")
	if cleanFolder == "" {
		cleanFolder = "general"
	}
	filename := fmt.Sprintf("%d_%s%s", time.Now().UTC().UnixNano(), hashHex[:12], ext)
	key := cleanFolder + "/" + filename

	if strings.EqualFold(s.cfg.Provider, "s3") && s.cfg.Endpoint != "" {
		if err := s.putS3Object(key, data, contentType, hashHex); err == nil {
			publicBase := strings.TrimRight(s.cfg.PublicURL, "/")
			if publicBase == "" || publicBase == "/uploads" {
				publicBase = fmt.Sprintf("%s/%s", strings.TrimRight(s.cfg.Endpoint, "/"), s.cfg.Bucket)
			}
			return &StoredObject{
				Key:         key,
				URL:         publicBase + "/" + key,
				SHA256Hash:  hashHex,
				ContentType: contentType,
				SizeBytes:   len(data),
			}, nil
		}
	}

	// Local filesystem fallback (always available)
	fullPath := filepath.Join(s.cfg.LocalDir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return nil, fmt.Errorf("creating upload dir: %w", err)
	}
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("writing local upload: %w", err)
	}

	publicBase := strings.TrimRight(s.cfg.PublicURL, "/")
	if publicBase == "" {
		publicBase = "/uploads"
	}
	return &StoredObject{
		Key:         key,
		URL:         publicBase + "/" + key,
		SHA256Hash:  hashHex,
		ContentType: contentType,
		SizeBytes:   len(data),
	}, nil
}

func (s *StorageService) LocalDir() string {
	return s.cfg.LocalDir
}

// ExtractTenantIDFromKey parses tenant ID from a key like "tenants/42/pod/file.jpg".
func ExtractTenantIDFromKey(key string) (uint, bool) {
	trimmed := strings.TrimLeft(key, "/")
	if !strings.HasPrefix(trimmed, "tenants/") {
		return 0, false
	}
	parts := strings.SplitN(trimmed, "/", 3)
	if len(parts) < 2 {
		return 0, false
	}
	var tid uint
	if _, err := fmt.Sscanf(parts[1], "%d", &tid); err != nil || tid == 0 {
		return 0, false
	}
	return tid, true
}

func (s *StorageService) ensureBucket() error {
	emptySum := sha256.Sum256(nil)
	return s.signedS3Request(http.MethodPut, "/"+s.cfg.Bucket, nil, "", hex.EncodeToString(emptySum[:]))
}

func (s *StorageService) putS3Object(key string, data []byte, contentType, payloadHash string) error {
	path := fmt.Sprintf("/%s/%s", s.cfg.Bucket, strings.TrimLeft(key, "/"))
	return s.signedS3Request(http.MethodPut, path, data, contentType, payloadHash)
}

// AWS Signature V4 using Go standard library only (compatible with MinIO & AWS S3).
func (s *StorageService) signedS3Request(method, canonicalURI string, body []byte, contentType, payloadHash string) error {
	endpoint := strings.TrimRight(s.cfg.Endpoint, "/")
	urlStr := endpoint + canonicalURI

	req, err := http.NewRequest(method, urlStr, bytes.NewReader(body))
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := s.cfg.Region
	if region == "" {
		region = "us-east-1"
	}

	host := req.URL.Host
	req.Header.Set("Host", host)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		"",
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKey, credentialScope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if method == http.MethodPut && resp.StatusCode == http.StatusConflict {
		return nil // Bucket already exists
	}
	return fmt.Errorf("s3 request %s %s failed with status %d", method, canonicalURI, resp.StatusCode)
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

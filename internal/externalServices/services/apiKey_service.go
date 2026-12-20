package services

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"protrack-backend/internal/app/domain/entities"
	"time"
)

type SenderRecord struct {
	ID              uint       `json:"id"`
	TenantID        uint       `json:"tenant_id"`
	Name            string     `json:"name"`
	Document        string     `json:"document"`
	Address         string     `json:"address"`
	PhoneNumber     string     `json:"phone_number"`
	Email           string     `json:"email"`
	APIKeyPrefix    string     `json:"api_key_prefix"`
	IsActive        bool       `json:"is_active"`
	WebhookURL      *string    `json:"webhook_url,omitempty"`
	PlanTier        string     `json:"plan_tier"`
	UserID          *uint      `json:"user_id,omitempty"`
	APIKeyRotatedAt *time.Time `json:"api_key_rotated_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	TotalPackages   int64      `json:"total_packages"`
	TotalBilled     float64    `json:"total_billed"`
	TotalPaid       float64    `json:"total_paid"`
}

type APIKeyService struct {
	db *sql.DB
}

func NewAPIKeyService(db *sql.DB) *APIKeyService {
	return &APIKeyService{db: db}
}

func (s *APIKeyService) ValidateAPIKey(apiKey string) (*entities.Sender, error) {
	hashedKey := HashAPIKey(apiKey)

	query := `
		SELECT id, COALESCE(tenant_id, 1), name, document, address, phonenumber, email, api_key, is_active
		FROM senders
		WHERE api_key = $1 AND is_active = true
	`

	var sender entities.Sender
	err := s.db.QueryRow(query, hashedKey).Scan(
		&sender.ID,
		&sender.TenantID,
		&sender.Name,
		&sender.Document,
		&sender.Address,
		&sender.PhoneNumber,
		&sender.Email,
		&sender.APIKey,
		&sender.IsActive,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("invalid API key")
		}
		return nil, fmt.Errorf("error validating API key: %w", err)
	}

	return &sender, nil
}

func (s *APIKeyService) CreateSenderWithAPIKey(name, document, address, phoneNumber, email string) (*entities.Sender, string, error) {
	return s.CreateSenderWithTenant(1, name, document, address, phoneNumber, email, nil, "standard")
}

func (s *APIKeyService) CreateSenderWithTenant(tenantID uint, name, document, address, phoneNumber, email string, userID *uint, planTier string) (*entities.Sender, string, error) {
	if tenantID == 0 {
		tenantID = 1
	}
	if planTier == "" {
		planTier = "standard"
	}

	apiKey, err := generateAPIKey()
	if err != nil {
		return nil, "", err
	}

	hashedKey := HashAPIKey(apiKey)
	prefix := apiKey
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}

	query := `
		INSERT INTO senders (tenant_id, name, document, address, phonenumber, email, api_key, api_key_prefix, is_active, user_id, plan_tier)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true, $9, $10)
		RETURNING id
	`

	var sender entities.Sender
	sender.TenantID = tenantID
	sender.Name = name
	sender.Document = document
	sender.Address = address
	sender.PhoneNumber = phoneNumber
	sender.Email = email
	sender.APIKey = apiKey
	sender.IsActive = true

	err = s.db.QueryRow(query, tenantID, name, document, address, phoneNumber, email, hashedKey, prefix, userID, planTier).Scan(&sender.ID)
	if err != nil {
		return nil, "", fmt.Errorf("error creating sender: %w", err)
	}

	return &sender, apiKey, nil
}

func (s *APIKeyService) RotateAPIKey(senderID, tenantID uint) (string, string, error) {
	apiKey, err := generateAPIKey()
	if err != nil {
		return "", "", err
	}
	hashedKey := HashAPIKey(apiKey)
	prefix := apiKey[:16]

	res, err := s.db.Exec(`
		UPDATE senders
		SET api_key = $1, api_key_prefix = $2, api_key_rotated_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = $3 AND tenant_id = $4
	`, hashedKey, prefix, senderID, tenantID)
	if err != nil {
		return "", "", fmt.Errorf("error rotating API key: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return "", "", sql.ErrNoRows
	}
	return apiKey, prefix, nil
}

func (s *APIKeyService) SetSenderActive(senderID, tenantID uint, active bool) error {
	res, err := s.db.Exec(`
		UPDATE senders
		SET is_active = $1, updated_at = CURRENT_TIMESTAMP
		WHERE id = $2 AND tenant_id = $3
	`, active, senderID, tenantID)
	if err != nil {
		return fmt.Errorf("error updating sender status: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *APIKeyService) ListSenders(tenantID uint, search string, limit, offset int) ([]SenderRecord, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}

	var total int64
	countQuery := `
		SELECT COUNT(*) FROM senders
		WHERE tenant_id = $1
		  AND ($2 = '' OR name ILIKE '%' || $2 || '%' OR email ILIKE '%' || $2 || '%' OR document ILIKE '%' || $2 || '%')
	`
	if err := s.db.QueryRow(countQuery, tenantID, search).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `
		SELECT
			s.id, s.tenant_id, s.name, s.document, s.address, s.phonenumber, s.email,
			COALESCE(s.api_key_prefix, 'sk_protrack'), s.is_active, s.webhook_url,
			COALESCE(s.plan_tier, 'standard'), s.user_id, s.api_key_rotated_at, s.created_at,
			COUNT(p.id) AS total_packages,
			COALESCE(SUM(c.cost_sending), 0) AS total_billed,
			COALESCE(SUM(CASE WHEN c.is_paid THEN c.cost_sending ELSE 0 END), 0) AS total_paid
		FROM senders s
		LEFT JOIN packages p ON p.idsender = s.id AND p.status <> 'cancelado'
		LEFT JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE s.tenant_id = $1
		  AND ($2 = '' OR s.name ILIKE '%' || $2 || '%' OR s.email ILIKE '%' || $2 || '%' OR s.document ILIKE '%' || $2 || '%')
		GROUP BY s.id
		ORDER BY s.created_at DESC, s.id DESC
		LIMIT $3 OFFSET $4
	`

	rows, err := s.db.Query(query, tenantID, search, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]SenderRecord, 0)
	for rows.Next() {
		var r SenderRecord
		if err := rows.Scan(
			&r.ID, &r.TenantID, &r.Name, &r.Document, &r.Address, &r.PhoneNumber, &r.Email,
			&r.APIKeyPrefix, &r.IsActive, &r.WebhookURL, &r.PlanTier, &r.UserID,
			&r.APIKeyRotatedAt, &r.CreatedAt, &r.TotalPackages, &r.TotalBilled, &r.TotalPaid,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, r)
	}
	return list, total, rows.Err()
}

func (s *APIKeyService) GetSenderByID(senderID, tenantID uint) (*SenderRecord, error) {
	query := `
		SELECT
			s.id, s.tenant_id, s.name, s.document, s.address, s.phonenumber, s.email,
			COALESCE(s.api_key_prefix, 'sk_protrack'), s.is_active, s.webhook_url,
			COALESCE(s.plan_tier, 'standard'), s.user_id, s.api_key_rotated_at, s.created_at,
			COUNT(p.id) AS total_packages,
			COALESCE(SUM(c.cost_sending), 0) AS total_billed,
			COALESCE(SUM(CASE WHEN c.is_paid THEN c.cost_sending ELSE 0 END), 0) AS total_paid
		FROM senders s
		LEFT JOIN packages p ON p.idsender = s.id AND p.status <> 'cancelado'
		LEFT JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE s.id = $1 AND s.tenant_id = $2
		GROUP BY s.id
	`
	var r SenderRecord
	err := s.db.QueryRow(query, senderID, tenantID).Scan(
		&r.ID, &r.TenantID, &r.Name, &r.Document, &r.Address, &r.PhoneNumber, &r.Email,
		&r.APIKeyPrefix, &r.IsActive, &r.WebhookURL, &r.PlanTier, &r.UserID,
		&r.APIKeyRotatedAt, &r.CreatedAt, &r.TotalPackages, &r.TotalBilled, &r.TotalPaid,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *APIKeyService) GetSenderByUserID(userID uint) (*SenderRecord, error) {
	query := `
		SELECT
			s.id, s.tenant_id, s.name, s.document, s.address, s.phonenumber, s.email,
			COALESCE(s.api_key_prefix, 'sk_protrack'), s.is_active, s.webhook_url,
			COALESCE(s.plan_tier, 'standard'), s.user_id, s.api_key_rotated_at, s.created_at,
			COUNT(p.id) AS total_packages,
			COALESCE(SUM(c.cost_sending), 0) AS total_billed,
			COALESCE(SUM(CASE WHEN c.is_paid THEN c.cost_sending ELSE 0 END), 0) AS total_paid
		FROM senders s
		LEFT JOIN packages p ON p.idsender = s.id AND p.status <> 'cancelado'
		LEFT JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE s.user_id = $1
		GROUP BY s.id
	`
	var r SenderRecord
	err := s.db.QueryRow(query, userID).Scan(
		&r.ID, &r.TenantID, &r.Name, &r.Document, &r.Address, &r.PhoneNumber, &r.Email,
		&r.APIKeyPrefix, &r.IsActive, &r.WebhookURL, &r.PlanTier, &r.UserID,
		&r.APIKeyRotatedAt, &r.CreatedAt, &r.TotalPackages, &r.TotalBilled, &r.TotalPaid,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func generateAPIKey() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("error generando API key: %w", err)
	}
	return "sk_" + hex.EncodeToString(bytes), nil
}

func HashAPIKey(apiKey string) string {
	hash := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(hash[:])
}

package saas

import (
	"context"
	"database/sql"
	"encoding/json"
	"protrack-backend/internal/app/infrastructure/security"
)

// ProviderCredentials holds decrypted per-tenant integration settings.
type ProviderCredentials struct {
	Config  map[string]interface{}
	Secrets map[string]string
	Active  bool
}

// LoadProviderConfig reads and decrypts a tenant's configured credentials for provider.
// Returns (nil, false, nil) if the tenant has no active integration row for that provider.
func LoadProviderConfig(ctx context.Context, db *sql.DB, encryptionKey string, tenantID uint, provider string) (*ProviderCredentials, bool, error) {
	if db == nil || tenantID == 0 || provider == "" {
		return nil, false, nil
	}
	var cfgRaw []byte
	var encSecrets sql.NullString
	var active bool
	err := db.QueryRowContext(ctx, `
		SELECT COALESCE(config, '{}'::jsonb), secrets_encrypted, COALESCE(is_active, false)
		FROM tenant_integrations
		WHERE tenant_id = $1 AND provider = $2
	`, tenantID, provider).Scan(&cfgRaw, &encSecrets, &active)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !active {
		return nil, false, nil
	}

	creds := &ProviderCredentials{
		Config:  map[string]interface{}{},
		Secrets: map[string]string{},
		Active:  active,
	}
	_ = json.Unmarshal(cfgRaw, &creds.Config)

	if encSecrets.Valid && encSecrets.String != "" && encryptionKey != "" {
		plain, err := security.DecryptAESGCM(encSecrets.String, encryptionKey)
		if err != nil {
			return nil, false, err
		}
		_ = json.Unmarshal([]byte(plain), &creds.Secrets)
	}
	return creds, true, nil
}

// ConfigString safely reads a string value from ProviderCredentials.Config.
func (c *ProviderCredentials) ConfigString(key string) string {
	if c == nil || c.Config == nil {
		return ""
	}
	if s, ok := c.Config[key].(string); ok {
		return s
	}
	return ""
}

// SecretString safely reads a string value from ProviderCredentials.Secrets.
func (c *ProviderCredentials) SecretString(key string) string {
	if c == nil || c.Secrets == nil {
		return ""
	}
	return c.Secrets[key]
}

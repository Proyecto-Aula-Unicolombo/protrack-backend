package audit

import (
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type AuditLogEntry struct {
	ID         int64                  `json:"id"`
	TenantID   uint                   `json:"tenant_id"`
	ActorType  string                 `json:"actor_type"`
	ActorID    *uint                  `json:"actor_id,omitempty"`
	ActorRole  string                 `json:"actor_role"`
	Action     string                 `json:"action"`
	EntityType string                 `json:"entity_type"`
	EntityID   string                 `json:"entity_id"`
	IPAddress  string                 `json:"ip_address"`
	UserAgent  string                 `json:"user_agent"`
	Metadata   map[string]interface{} `json:"metadata"`
	CreatedAt  time.Time              `json:"created_at"`
}

type AuditService struct {
	db *sql.DB
}

func NewAuditService(db *sql.DB) *AuditService {
	return &AuditService{db: db}
}

func (s *AuditService) Log(c fiber.Ctx, action, entityType, entityID string, metadata map[string]interface{}) {
	if s == nil || s.db == nil {
		return
	}
	tid, ok := c.Locals("tenant_id").(uint)
	if !ok || tid == 0 {
		log.Printf("[AUDIT] skipped log (%s %s:%s): missing tenant_id", action, entityType, entityID)
		return
	}

	actorType := "system"
	var actorID *uint
	actorRole := "system"

	if uid, ok := c.Locals("user_id").(uint); ok && uid > 0 {
		actorType = "user"
		actorID = &uid
		if role, ok := c.Locals("user_role").(string); ok {
			actorRole = role
		}
	} else if sid, ok := c.Locals("sender_id").(uint); ok && sid > 0 {
		actorType = "sender"
		actorID = &sid
		actorRole = "sender"
	}

	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		metaJSON = []byte("{}")
	}

	_, err = s.db.Exec(`
		INSERT INTO audit_logs (tenant_id, actor_type, actor_id, actor_role, action, entity_type, entity_id, ip_address, user_agent, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, tid, actorType, actorID, actorRole, action, entityType, entityID, c.IP(), c.Get("User-Agent"), metaJSON)
	if err != nil {
		log.Printf("[AUDIT] failed writing log (%s %s:%s): %v", action, entityType, entityID, err)
	}
}

// Middleware automatically records mutating authenticated API requests for RN-35 compliance.
func (s *AuditService) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		err := c.Next()
		method := c.Method()
		if method == fiber.MethodGet || method == fiber.MethodHead || method == fiber.MethodOptions {
			return err
		}
		path := c.Path()
		// Skip high-frequency GPS telemetry pings to avoid flooding audit_logs
		if strings.HasPrefix(path, "/api/v1/tracks") || strings.HasPrefix(path, "/api/v1/stops/register") {
			return err
		}
		status := c.Response().StatusCode()
		if status >= 200 && status < 400 {
			entityType := extractEntityType(path)
			entityID := c.Params("id")
			if entityID == "" {
				entityID = c.Params("numPackage")
			}
			s.Log(c, method+" "+path, entityType, entityID, map[string]interface{}{
				"status_code": status,
				"method":      method,
			})
		}
		return err
	}
}

func extractEntityType(path string) string {
	trimmed := strings.TrimPrefix(path, "/api/v1/")
	trimmed = strings.TrimPrefix(trimmed, "/external/api/v1/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) > 0 && parts[0] != "" {
		return parts[0]
	}
	return "api"
}

func (s *AuditService) List(tenantID uint, isGlobal bool, entityType, action string, limit, offset int) ([]AuditLogEntry, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	var total int64
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM audit_logs
		WHERE ($1::boolean = true OR tenant_id = $2)
		  AND ($3 = '' OR entity_type = $3)
		  AND ($4 = '' OR action ILIKE '%' || $4 || '%')
	`, isGlobal, tenantID, entityType, action).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	rows, err := s.db.Query(`
		SELECT id, tenant_id, actor_type, actor_id, COALESCE(actor_role, ''), action, entity_type, COALESCE(entity_id, ''),
		       COALESCE(ip_address, ''), COALESCE(user_agent, ''), metadata, created_at
		FROM audit_logs
		WHERE ($1::boolean = true OR tenant_id = $2)
		  AND ($3 = '' OR entity_type = $3)
		  AND ($4 = '' OR action ILIKE '%' || $4 || '%')
		ORDER BY created_at DESC, id DESC
		LIMIT $5 OFFSET $6
	`, isGlobal, tenantID, entityType, action, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	entries := make([]AuditLogEntry, 0)
	for rows.Next() {
		var e AuditLogEntry
		var actorID sql.NullInt64
		var rawMeta []byte
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.ActorType, &actorID, &e.ActorRole,
			&e.Action, &e.EntityType, &e.EntityID, &e.IPAddress, &e.UserAgent,
			&rawMeta, &e.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		if actorID.Valid {
			v := uint(actorID.Int64)
			e.ActorID = &v
		}
		_ = json.Unmarshal(rawMeta, &e.Metadata)
		entries = append(entries, e)
	}
	return entries, total, rows.Err()
}

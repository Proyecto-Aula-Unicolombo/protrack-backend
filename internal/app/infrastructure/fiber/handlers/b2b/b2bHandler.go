package b2b

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"path/filepath"
	"protrack-backend/internal/app/infrastructure/adapters/output/smtp"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/externalServices/services"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type B2BPlatformHandler struct {
	db            *sql.DB
	apiKeyService *services.APIKeyService
	storageSvc    *storage.StorageService
	emailSender   *smtp.EmailSender
	cfg           *config.Config
	httpClient    *http.Client
}

func NewB2BPlatformHandler(
	db *sql.DB,
	apiKeyService *services.APIKeyService,
	storageSvc *storage.StorageService,
	emailSender *smtp.EmailSender,
	cfg *config.Config,
) *B2BPlatformHandler {
	return &B2BPlatformHandler{
		db:            db,
		apiKeyService: apiKeyService,
		storageSvc:    storageSvc,
		emailSender:   emailSender,
		cfg:           cfg,
		httpClient:    &http.Client{Timeout: 10 * time.Second},
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// MEDIA UPLOAD (MinIO S3 / Local Disk + Ley 527 SHA-256)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) UploadFile(ctx fiber.Ctx) error {
	if h.storageSvc == nil {
		return ctx.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "storage_unavailable"})
	}
	folder := ctx.FormValue("folder", "uploads")
	fileHeader, err := ctx.FormFile("file")
	if err != nil || fileHeader == nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "missing_file", "message": "Adjunta un archivo en el campo 'file'"})
	}
	f, err := fileHeader.Open()
	if err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "file_open_failed"})
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 15*1024*1024+1))
	if err != nil || len(data) > 15*1024*1024 {
		return ctx.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "file_too_large", "message": "El archivo excede 15 MB"})
	}
	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant", "message": "Contexto de empresa inválido"})
	}
	quotaSvc := saas.NewQuotaService(h.db)
	if err := quotaSvc.CheckStorageQuota(ctx.Context(), tenantID, int64(len(data))); err != nil {
		return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "storage_quota_exceeded", "message": err.Error()})
	}
	obj, err := h.storageSvc.SaveBytesForTenant(tenantID, data, folder, filepath.Ext(fileHeader.Filename), fileHeader.Header.Get("Content-Type"))
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "upload_failed", "message": err.Error()})
	}
	quotaSvc.RecordStorageUsage(ctx.Context(), tenantID, int64(obj.SizeBytes))
	obj.URL = h.storageSvc.SignURL(obj.URL)
	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{"data": obj})
}

// ═══════════════════════════════════════════════════════════════════════════
// B2B SENDERS MANAGEMENT (Admin + Self-Service Portal H3)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) ListSenders(ctx fiber.Ctx) error {
	params := utils.GetPaginationParams(ctx)
	tid, isGlobal := middleware.FilterTenantID(ctx)
	list, total, err := h.apiKeyService.ListSenders(tid, isGlobal, ctx.Query("search"), params.Limit, params.Offset)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "list_senders_failed"})
	}
	return ctx.JSON(utils.NewPaginationResponse(list, int(total), params.Page, params.Limit))
}

func (h *B2BPlatformHandler) CreateSender(ctx fiber.Ctx) error {
	var req struct {
		Name           string `json:"name"`
		Document       string `json:"document"`
		Address        string `json:"address"`
		PhoneNumber    string `json:"phone_number"`
		Email          string `json:"email"`
		PlanTier       string `json:"plan_tier"`
		PortalPassword string `json:"portal_password,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	if req.Name == "" || req.Document == "" || req.Email == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "name, document y email son obligatorios"})
	}

	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant", "message": "Contexto de empresa inválido"})
	}
	var userID *uint
	if req.PortalPassword != "" && len(req.PortalPassword) >= 8 {
		hash, err := utils.HashPassword(req.PortalPassword)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "hash_error"})
		}
		var uid uint
		err = h.db.QueryRow(`
			INSERT INTO users (tenant_id, name, lastname, email, password, role)
			VALUES ($1, $2, 'Portal B2B', $3, $4, 'sender')
			RETURNING id
		`, tenantID, req.Name, req.Email, hash).Scan(&uid)
		if err != nil {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "portal_user_exists",
				"message": "No se pudo crear el usuario del portal B2B (correo duplicado)",
			})
		}
		userID = &uid
	}

	sender, plainKey, err := h.apiKeyService.CreateSenderWithTenant(tenantID, req.Name, req.Document, req.Address, req.PhoneNumber, req.Email, userID, req.PlanTier)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "sender_create_failed", "message": err.Error()})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Empresa remitente B2B creada correctamente. Guarda la API Key, solo se muestra una vez.",
		"data": fiber.Map{
			"id":            sender.ID,
			"name":          sender.Name,
			"document":      sender.Document,
			"email":         sender.Email,
			"api_key":       plainKey,
			"portal_access": userID != nil,
		},
	})
}

func (h *B2BPlatformHandler) RotateSenderKey(ctx fiber.Ctx) error {
	senderID, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || senderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	tid, isGlobal := middleware.FilterTenantID(ctx)
	plainKey, prefix, err := h.apiKeyService.RotateAPIKey(uint(senderID), tid, isGlobal)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_not_found"})
	}
	return ctx.JSON(fiber.Map{
		"message":        "API Key rotada correctamente",
		"api_key":        plainKey,
		"api_key_prefix": prefix,
	})
}

func (h *B2BPlatformHandler) ToggleSenderStatus(ctx fiber.Ctx) error {
	senderID, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || senderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	var req struct {
		IsActive bool `json:"is_active"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	tid, isGlobal := middleware.FilterTenantID(ctx)
	if err := h.apiKeyService.SetSenderActive(uint(senderID), tid, isGlobal, req.IsActive); err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_not_found"})
	}
	return ctx.JSON(fiber.Map{"message": "Estado de remitente actualizado", "is_active": req.IsActive})
}

// B2B Portal Self-Service: Profile, Own Key Rotation, Own SLA Analytics, Own Invoices
func (h *B2BPlatformHandler) B2BPortalProfile(ctx fiber.Ctx) error {
	sender, err := h.apiKeyService.GetSenderByUserID(middleware.GetUserID(ctx))
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_profile_not_found"})
	}
	return ctx.JSON(fiber.Map{"data": sender})
}

func (h *B2BPlatformHandler) B2BPortalRotateOwnKey(ctx fiber.Ctx) error {
	sender, err := h.apiKeyService.GetSenderByUserID(middleware.GetUserID(ctx))
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_profile_not_found"})
	}
	plainKey, prefix, err := h.apiKeyService.RotateAPIKey(sender.ID, sender.TenantID, false)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "rotate_failed"})
	}
	return ctx.JSON(fiber.Map{"api_key": plainKey, "api_key_prefix": prefix})
}

func (h *B2BPlatformHandler) B2BPortalAnalytics(ctx fiber.Ctx) error {
	senderID := middleware.GetSenderID(ctx)
	if senderID == 0 {
		if s, err := h.apiKeyService.GetSenderByUserID(middleware.GetUserID(ctx)); err == nil {
			senderID = s.ID
		}
	}
	if senderID == 0 {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "sender_required"})
	}

	tid, isGlobal := middleware.FilterTenantID(ctx)
	var total, delivered, inTransit, pending, incident int64
	var totalBilled, totalPaid float64
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE p.status = 'entregado'),
			COUNT(*) FILTER (WHERE p.status = 'en camino'),
			COUNT(*) FILTER (WHERE p.status IN ('pendiente', 'asignado')),
			COUNT(*) FILTER (WHERE p.status = 'incidente'),
			COALESCE(SUM(c.cost_sending), 0),
			COALESCE(SUM(CASE WHEN c.is_paid THEN c.cost_sending ELSE 0 END), 0)
		FROM packages p
		JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE p.idsender = $1
		  AND ($2::boolean = true OR p.tenant_id = $3)
		  AND p.status <> 'cancelado'
	`, senderID, isGlobal, tid).Scan(&total, &delivered, &inTransit, &pending, &incident, &totalBilled, &totalPaid)

	slaPct := 100.0
	if total > 0 {
		slaPct = (float64(total-incident) / float64(total)) * 100.0
	}

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"total_packages":     total,
			"delivered_packages": delivered,
			"in_transit":         inTransit,
			"pending":            pending,
			"incidents":          incident,
			"sla_compliance_pct": slaPct,
			"total_billed_cop":   totalBilled,
			"total_paid_cop":     totalPaid,
			"balance_due_cop":    totalBilled - totalPaid,
		},
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// BILLING, CONSOLIDATED INVOICES & PAYMENT GATEWAYS (Horizontes 3-4)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) ListInvoices(ctx fiber.Ctx) error {
	tenantID, isGlobal := middleware.FilterTenantID(ctx)
	senderID := middleware.GetSenderID(ctx)
	if middleware.GetUserRole(ctx) != "sender" {
		if sStr := ctx.Query("sender_id"); sStr != "" {
			if v, err := strconv.ParseUint(sStr, 10, 32); err == nil {
				senderID = uint(v)
			}
		} else {
			senderID = 0
		}
	}

	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT i.id, i.tenant_id, i.sender_id, s.name, i.invoice_number, i.period_start, i.period_end,
		       i.total_packages, i.subtotal, i.tax, i.total_amount, i.currency, i.status,
		       COALESCE(i.checkout_url, ''), i.paid_at, i.created_at
		FROM invoices i
		JOIN senders s ON s.id = i.sender_id
		WHERE ($1::boolean = true OR i.tenant_id = $2) AND ($3 = 0 OR i.sender_id = $3)
		ORDER BY i.created_at DESC
	`, isGlobal, tenantID, senderID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "list_invoices_failed"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id, tid, sid, pkgs int
		var sname, invNum, curr, st, url string
		var sub, tax, tot float64
		var pStart, pEnd, createdAt time.Time
		var paidAt sql.NullTime
		if rows.Scan(&id, &tid, &sid, &sname, &invNum, &pStart, &pEnd, &pkgs, &sub, &tax, &tot, &curr, &st, &url, &paidAt, &createdAt) == nil {
			item := fiber.Map{
				"id":             id,
				"tenant_id":      tid,
				"sender_id":      sid,
				"sender_name":    sname,
				"invoice_number": invNum,
				"period_start":   pStart.Format(time.RFC3339),
				"period_end":     pEnd.Format(time.RFC3339),
				"total_packages": pkgs,
				"subtotal":       sub,
				"tax":            tax,
				"total_amount":   tot,
				"currency":       curr,
				"status":         st,
				"checkout_url":   url,
				"created_at":     createdAt.Format(time.RFC3339),
			}
			if paidAt.Valid {
				item["paid_at"] = paidAt.Time.Format(time.RFC3339)
			}
			list = append(list, item)
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *B2BPlatformHandler) GenerateInvoice(ctx fiber.Ctx) error {
	var req struct {
		SenderID uint `json:"sender_id"`
	}
	_ = ctx.Bind().Body(&req)
	if middleware.GetUserRole(ctx) == "sender" {
		req.SenderID = middleware.GetSenderID(ctx)
	}
	if req.SenderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "sender_id_required"})
	}

	tenantID, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}

	// Read regional tax rate & currency from tenant settings (no hardcoded 19% / COP)
	taxRate := 0.19
	currency := "COP"
	prefix := "PTK"
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT COALESCE(tax_rate, 0.19), COALESCE(currency, 'COP'), COALESCE(package_prefix, 'PTK')
		FROM tenants WHERE id = $1
	`, tenantID).Scan(&taxRate, &currency, &prefix)

	var totalPkgs int
	var subtotal float64
	err = h.db.QueryRowContext(ctx.Context(), `
		SELECT COUNT(*), COALESCE(SUM(c.cost_sending), 0)
		FROM packages p
		JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE p.idsender = $1 AND p.tenant_id = $2 AND p.status <> 'cancelado' AND c.is_paid = false
	`, req.SenderID, tenantID).Scan(&totalPkgs, &subtotal)
	if err != nil || totalPkgs == 0 {
		return ctx.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"error":   "nothing_to_invoice",
			"message": "No hay paquetes pendientes de cobro para este remitente",
		})
	}

	tax := subtotal * taxRate
	totalAmount := subtotal + tax
	invNumber := fmt.Sprintf("%s-INV-%d-%d", prefix, req.SenderID, time.Now().UTC().Unix())

	checkoutURL := fmt.Sprintf("%s/b2b/facturas?pay=%s", h.cfg.PublicBaseURL, invNumber)
	wompiPub := h.cfg.Payments.WompiPublicKey
	wompiInt := h.cfg.Payments.WompiIntegrity
	if creds, ok, _ := saas.LoadProviderConfig(ctx.Context(), h.db, h.cfg.JWTSecret, tenantID, "wompi"); ok {
		if pk := creds.ConfigString("public_key"); pk != "" {
			wompiPub = pk
		}
		if ik := creds.SecretString("integrity_secret"); ik != "" {
			wompiInt = ik
		} else if ik := creds.SecretString("api_key"); ik != "" {
			wompiInt = ik
		}
	}
	if wompiPub != "" && currency == "COP" {
		amountCents := int64(totalAmount * 100)
		sigRaw := fmt.Sprintf("%s%dCOP%s", invNumber, amountCents, wompiInt)
		sigHash := sha256.Sum256([]byte(sigRaw))
		base := h.cfg.Payments.WompiBaseURL
		if base == "" {
			base = "https://checkout.wompi.co/p"
		}
		checkoutURL = fmt.Sprintf(
			"%s/?public-key=%s&currency=COP&amount-in-cents=%d&reference=%s&signature:integrity=%s",
			strings.TrimRight(base, "/"), wompiPub, amountCents, invNumber, hex.EncodeToString(sigHash[:]),
		)
	}

	var invID uint
	err = h.db.QueryRowContext(ctx.Context(), `
		INSERT INTO invoices (tenant_id, sender_id, invoice_number, period_start, period_end, total_packages, subtotal, tax, total_amount, currency, status, checkout_url)
		VALUES ($1, $2, $3, CURRENT_TIMESTAMP - INTERVAL '30 days', CURRENT_TIMESTAMP, $4, $5, $6, $7, $8, 'issued', $9)
		RETURNING id
	`, tenantID, req.SenderID, invNumber, totalPkgs, subtotal, tax, totalAmount, currency, checkoutURL).Scan(&invID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "invoice_create_failed"})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message": "Factura consolidada generada",
		"data": fiber.Map{
			"id":             invID,
			"invoice_number": invNumber,
			"total_packages": totalPkgs,
			"subtotal":       subtotal,
			"tax":            tax,
			"total_amount":   totalAmount,
			"checkout_url":   checkoutURL,
		},
	})
}

func (h *B2BPlatformHandler) MarkInvoicePaid(ctx fiber.Ctx) error {
	invID, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || invID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	var req struct {
		Gateway     string `json:"gateway"`
		ExternalRef string `json:"external_ref"`
	}
	_ = ctx.Bind().Body(&req)
	if req.Gateway == "" {
		req.Gateway = "manual"
	}

	tx, err := h.db.Begin()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	tid, isGlobal := middleware.FilterTenantID(ctx)
	var senderID, invTenantID uint
	var currency string
	var amount float64
	if err := tx.QueryRow(`
		UPDATE invoices SET status = 'paid', paid_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)
		RETURNING sender_id, tenant_id, total_amount, currency
	`, invID, isGlobal, tid).Scan(&senderID, &invTenantID, &amount, &currency); err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "invoice_not_found"})
	}

	// Mark ONLY this tenant & sender's unpaid packages as paid
	_, _ = tx.Exec(`
		UPDATE comercialinformations c
		SET is_paid = true, payment_gateway = $1, payment_reference = $2, paid_at = CURRENT_TIMESTAMP
		FROM packages p
		WHERE p.idcomercialinformation = c.id AND p.idsender = $3 AND p.tenant_id = $4 AND c.is_paid = false
	`, req.Gateway, req.ExternalRef, senderID, invTenantID)

	_, _ = tx.Exec(`
		INSERT INTO payment_transactions (tenant_id, invoice_id, gateway, external_ref, amount, currency, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'approved')
	`, invTenantID, invID, req.Gateway, req.ExternalRef, amount, currency)

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}
	return ctx.JSON(fiber.Map{"message": "Factura marcada como pagada y fletes conciliados"})
}

// ═══════════════════════════════════════════════════════════════════════════
// OMNICHANNEL NOTIFICATIONS (Horizonte 3: Email, Push FCM, WhatsApp, SMS)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) SendNotification(ctx fiber.Ctx) error {
	var req struct {
		Channel    string `json:"channel"` // email | push | whatsapp | sms
		Recipient  string `json:"recipient"`
		Subject    string `json:"subject"`
		Body       string `json:"body"`
		EntityType string `json:"entity_type,omitempty"`
		EntityID   string `json:"entity_id,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil || req.Channel == "" || req.Recipient == "" || req.Body == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "channel, recipient y body son obligatorios"})
	}

	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	tenantID := middleware.GetTenantID(ctx)
	quotaSvc := saas.NewQuotaService(h.db)
	// Transactional email is always allowed; WhatsApp/SMS/Push require omnichannel feature flag
	if channel != "email" && !middleware.IsSuperAdmin(ctx) && !quotaSvc.HasFeature(ctx.Context(), tenantID, "omnichannel") {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error":         "feature_disabled",
			"feature":       "omnichannel",
			"required_plan": "growth",
			"message":       "Las notificaciones WhatsApp, SMS y Push requieren el plan GROWTH o superior.",
		})
	}

	status := "sent"
	providerMsgID := ""
	errMsg := ""

	switch channel {
	case "email":
		if h.emailSender != nil {
			safeBody := html.EscapeString(req.Body)
			if err := h.emailSender.SendRawHTML(req.Recipient, req.Subject, "<p>"+safeBody+"</p>"); err != nil {
				status = "failed"
				errMsg = err.Error()
			}
		}
	case "whatsapp":
		waURL := h.cfg.Omnichannel.WhatsAppAPIURL
		waToken := h.cfg.Omnichannel.WhatsAppToken
		waPhoneID := h.cfg.Omnichannel.WhatsAppPhoneID
		if creds, ok, _ := saas.LoadProviderConfig(ctx.Context(), h.db, h.cfg.JWTSecret, tenantID, "whatsapp"); ok {
			if u := creds.ConfigString("api_url"); u != "" {
				waURL = strings.TrimRight(u, "/")
			}
			if pid := creds.ConfigString("phone_id"); pid != "" {
				waPhoneID = pid
			} else if pid := creds.ConfigString("host"); pid != "" {
				waPhoneID = pid
			}
			if tok := creds.SecretString("token"); tok != "" {
				waToken = tok
			} else if tok := creds.SecretString("api_key"); tok != "" {
				waToken = tok
			}
		}
		if waToken != "" && waPhoneID != "" {
			payload, _ := json.Marshal(map[string]interface{}{
				"messaging_product": "whatsapp",
				"to":                req.Recipient,
				"type":              "text",
				"text":              map[string]string{"body": req.Body},
			})
			u := fmt.Sprintf("%s/%s/messages", waURL, waPhoneID)
			httpReq, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader(payload))
			httpReq.Header.Set("Authorization", "Bearer "+waToken)
			httpReq.Header.Set("Content-Type", "application/json")
			if resp, err := h.httpClient.Do(httpReq); err != nil || resp.StatusCode >= 300 {
				status = "failed"
				if err != nil {
					errMsg = err.Error()
				} else {
					errMsg = fmt.Sprintf("whatsapp status %d", resp.StatusCode)
					_ = resp.Body.Close()
				}
			} else {
				providerMsgID = "wa-sent"
				_ = resp.Body.Close()
			}
		} else {
			status = "queued"
			providerMsgID = "simulated-wa-config-missing"
		}
	case "sms":
		sid := h.cfg.Omnichannel.TwilioAccountSID
		tok := h.cfg.Omnichannel.TwilioAuthToken
		from := h.cfg.Omnichannel.TwilioFromPhone
		if creds, ok, _ := saas.LoadProviderConfig(ctx.Context(), h.db, h.cfg.JWTSecret, tenantID, "twilio"); ok {
			if v := creds.ConfigString("account_sid"); v != "" {
				sid = v
			}
			if v := creds.ConfigString("from"); v != "" {
				from = v
			}
			if v := creds.SecretString("auth_token"); v != "" {
				tok = v
			} else if v := creds.SecretString("api_key"); v != "" {
				tok = v
			}
		}
		if sid != "" && tok != "" {
			form := fmt.Sprintf("To=%s&From=%s&Body=%s", req.Recipient, from, req.Body)
			u := fmt.Sprintf("https://api.twilio.com/2010-04-01/Accounts/%s/Messages.json", sid)
			httpReq, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(form))
			httpReq.SetBasicAuth(sid, tok)
			httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if resp, err := h.httpClient.Do(httpReq); err != nil || resp.StatusCode >= 300 {
				status = "failed"
				if err != nil {
					errMsg = err.Error()
				} else {
					errMsg = fmt.Sprintf("twilio status %d", resp.StatusCode)
					_ = resp.Body.Close()
				}
			} else {
				providerMsgID = "twilio-sent"
				_ = resp.Body.Close()
			}
		} else {
			status = "queued"
			providerMsgID = "simulated-sms-config-missing"
		}
	case "push":
		fcmKey := h.cfg.Omnichannel.FCMServerKey
		if creds, ok, _ := saas.LoadProviderConfig(ctx.Context(), h.db, h.cfg.JWTSecret, tenantID, "fcm"); ok {
			if v := creds.SecretString("server_key"); v != "" {
				fcmKey = v
			} else if v := creds.SecretString("api_key"); v != "" {
				fcmKey = v
			}
		}
		if fcmKey != "" {
			payload, _ := json.Marshal(map[string]interface{}{
				"to": req.Recipient,
				"notification": map[string]string{
					"title": req.Subject,
					"body":  req.Body,
				},
			})
			httpReq, _ := http.NewRequest(http.MethodPost, "https://fcm.googleapis.com/fcm/send", bytes.NewReader(payload))
			httpReq.Header.Set("Authorization", "key="+fcmKey)
			httpReq.Header.Set("Content-Type", "application/json")
			if resp, err := h.httpClient.Do(httpReq); err != nil || resp.StatusCode >= 300 {
				status = "failed"
				if err != nil {
					errMsg = err.Error()
				} else {
					errMsg = fmt.Sprintf("fcm status %d", resp.StatusCode)
					_ = resp.Body.Close()
				}
			} else {
				providerMsgID = "fcm-sent"
				_ = resp.Body.Close()
			}
		} else {
			status = "queued"
			providerMsgID = "simulated-fcm-config-missing"
		}
	default:
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_channel", "message": "Canal debe ser email, push, whatsapp o sms"})
	}

	_, _ = h.db.ExecContext(ctx.Context(), `
		INSERT INTO notification_logs (tenant_id, channel, recipient, subject, body, status, provider_message_id, error_message, entity_type, entity_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, middleware.GetTenantID(ctx), strings.ToLower(req.Channel), req.Recipient, req.Subject, req.Body, status, providerMsgID, errMsg, req.EntityType, req.EntityID)

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"status":              status,
		"provider_message_id": providerMsgID,
		"error_message":       errMsg,
	})
}

func (h *B2BPlatformHandler) ListNotifications(ctx fiber.Ctx) error {
	tid, isGlobal := middleware.FilterTenantID(ctx)
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT id, channel, recipient, COALESCE(subject, ''), COALESCE(body, ''), status, COALESCE(provider_message_id, ''), COALESCE(error_message, ''), created_at
		FROM notification_logs
		WHERE ($1::boolean = true OR tenant_id = $2)
		ORDER BY created_at DESC
		LIMIT 100
	`, isGlobal, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id int64
		var ch, rec, sub, body, st, pmid, emsg string
		var createdAt time.Time
		if rows.Scan(&id, &ch, &rec, &sub, &body, &st, &pmid, &emsg, &createdAt) == nil {
			list = append(list, fiber.Map{
				"id":                  id,
				"channel":             ch,
				"recipient":           rec,
				"subject":             sub,
				"body":                body,
				"status":              st,
				"provider_message_id": pmid,
				"error_message":       emsg,
				"created_at":          createdAt.Format(time.RFC3339),
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

// ═══════════════════════════════════════════════════════════════════════════
// E-COMMERCE CONNECTORS (Horizonte 4: Shopify, WooCommerce, VTEX)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) ListEcommerceIntegrations(ctx fiber.Ctx) error {
	tid, isGlobal := middleware.FilterTenantID(ctx)
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT e.id, e.sender_id, s.name, e.platform, e.store_url, e.is_active, e.created_at
		FROM ecommerce_integrations e
		JOIN senders s ON s.id = e.sender_id
		WHERE ($1::boolean = true OR e.tenant_id = $2)
		ORDER BY e.created_at DESC
	`, isGlobal, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id, sid int
		var sname, plat, url string
		var active bool
		var created time.Time
		if rows.Scan(&id, &sid, &sname, &plat, &url, &active, &created) == nil {
			list = append(list, fiber.Map{
				"id":          id,
				"sender_id":   sid,
				"sender_name": sname,
				"platform":    plat,
				"store_url":   url,
				"is_active":   active,
				"webhook_url": fmt.Sprintf("%s/external/webhooks/ecommerce/%s/%d", h.cfg.PublicBaseURL, plat, sid),
				"created_at":  created.Format(time.RFC3339),
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *B2BPlatformHandler) CreateEcommerceIntegration(ctx fiber.Ctx) error {
	var req struct {
		SenderID      uint   `json:"sender_id"`
		Platform      string `json:"platform"` // shopify | woocommerce | vtex
		StoreURL      string `json:"store_url"`
		WebhookSecret string `json:"webhook_secret"`
	}
	if err := ctx.Bind().Body(&req); err != nil || req.SenderID == 0 || req.StoreURL == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input"})
	}
	plat := strings.ToLower(strings.TrimSpace(req.Platform))
	if plat != "shopify" && plat != "woocommerce" && plat != "vtex" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_platform", "message": "Plataforma debe ser shopify, woocommerce o vtex"})
	}
	if _, err := middleware.WriteTenantID(ctx); err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	// Verify sender belongs to this tenant (prevents cross-tenant hijack!)
	var senderTenant uint
	if err := h.db.QueryRowContext(ctx.Context(), `SELECT tenant_id FROM senders WHERE id = $1`, req.SenderID).Scan(&senderTenant); err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_not_found"})
	}
	if !middleware.GetScope(ctx).CanAccessTenant(senderTenant) {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "sender_not_found"})
	}
	if req.WebhookSecret == "" {
		req.WebhookSecret = fmt.Sprintf("whsec_%d", time.Now().UnixNano())
	}

	var id uint
	err := h.db.QueryRowContext(ctx.Context(), `
		INSERT INTO ecommerce_integrations (tenant_id, sender_id, platform, store_url, webhook_secret)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`, senderTenant, req.SenderID, plat, req.StoreURL, req.WebhookSecret).Scan(&id)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "create_integration_failed"})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"data": fiber.Map{
			"id":             id,
			"platform":       plat,
			"webhook_secret": req.WebhookSecret,
			"webhook_url":    fmt.Sprintf("%s/external/webhooks/ecommerce/%s/%d", h.cfg.PublicBaseURL, plat, req.SenderID),
		},
	})
}

// ReceiveEcommerceWebhook ingests Shopify / WooCommerce / VTEX order webhooks and creates ProTrack packages automatically.
func (h *B2BPlatformHandler) ReceiveEcommerceWebhook(ctx fiber.Ctx) error {
	platform := strings.ToLower(ctx.Params("platform"))
	senderID, err := strconv.ParseUint(ctx.Params("senderId"), 10, 32)
	if err != nil || senderID == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_sender"})
	}

	var secret, senderAddr, pkgPrefix string
	var tenantID uint
	var tenantActive bool
	err = h.db.QueryRowContext(ctx.Context(), `
		SELECT e.webhook_secret, s.address, s.tenant_id, COALESCE(t.is_active, false), COALESCE(t.package_prefix, 'PTK')
		FROM ecommerce_integrations e
		JOIN senders s ON s.id = e.sender_id
		JOIN tenants t ON t.id = s.tenant_id
		WHERE e.sender_id = $1 AND e.platform = $2 AND e.is_active = true
		LIMIT 1
	`, senderID, platform).Scan(&secret, &senderAddr, &tenantID, &tenantActive, &pkgPrefix)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "integration_not_found"})
	}
	if !tenantActive {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "tenant_suspended"})
	}

	// Enforce ecommerce feature flag and monthly package quota before ingesting webhook order
	quotaSvc := saas.NewQuotaService(h.db)
	if !quotaSvc.HasFeature(ctx.Context(), tenantID, "ecommerce") {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "feature_disabled", "feature": "ecommerce"})
	}
	if err := quotaSvc.CheckPackageQuota(ctx.Context(), tenantID, 1); err != nil {
		return ctx.Status(fiber.StatusPaymentRequired).JSON(fiber.Map{"error": "quota_exceeded", "message": err.Error()})
	}

	// Mandatory HMAC-SHA256 webhook signature verification (prevents forged cross-tenant order injection)
	rawBody := ctx.Body()
	sig := ctx.Get("X-Shopify-Hmac-Sha256")
	if sig == "" {
		sig = ctx.Get("X-WC-Webhook-Signature")
	}
	if sig == "" {
		sig = ctx.Get("X-ProTrack-Signature")
	}
	if strings.TrimSpace(sig) == "" {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error":   "missing_webhook_signature",
			"message": "Firma HMAC obligatoria (X-ProTrack-Signature / X-Shopify-Hmac-Sha256 / X-WC-Webhook-Signature)",
		})
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expectedB64 := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	expectedHex := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expectedB64)) && !hmac.Equal([]byte(sig), []byte(expectedHex)) {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "invalid_webhook_signature"})
	}

	var payload struct {
		OrderID       string  `json:"order_id"`
		Name          string  `json:"name"`
		CustomerName  string  `json:"customer_name"`
		CustomerLast  string  `json:"customer_lastname"`
		CustomerEmail string  `json:"customer_email"`
		CustomerPhone string  `json:"customer_phone"`
		Destination   string  `json:"destination"`
		TotalPrice    float64 `json:"total_price"`
		ShippingCost  float64 `json:"shipping_cost"`
		WeightKg      float64 `json:"weight_kg"`
		Description   string  `json:"description"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
	}

	if payload.ShippingCost <= 0 {
		payload.ShippingCost = 25000
	}
	if payload.WeightKg <= 0 {
		payload.WeightKg = 1.5
	}
	if payload.CustomerEmail == "" {
		payload.CustomerEmail = fmt.Sprintf("cliente_%d@%s.local", time.Now().Unix(), platform)
	}
	if payload.CustomerName == "" {
		payload.CustomerName = "Cliente"
	}
	if payload.CustomerLast == "" {
		payload.CustomerLast = strings.ToUpper(platform)
	}
	if payload.CustomerPhone == "" {
		payload.CustomerPhone = "+57 300 000 0000"
	}
	if payload.Destination == "" {
		payload.Destination = "Dirección pendiente de confirmación, Cartagena"
	}
	extRef := payload.OrderID
	if extRef == "" {
		extRef = payload.Name
	}
	numPkg := fmt.Sprintf("%s-EC-%s-%d", pkgPrefix, strings.ToUpper(platform[:3]), time.Now().UTC().UnixNano()%10000000)

	tx, err := h.db.Begin()
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var addrID, comID, recID, pkgID uint
	_ = tx.QueryRow(`INSERT INTO addresspackages (origin, destination) VALUES ($1, $2) RETURNING id`, senderAddr, payload.Destination).Scan(&addrID)
	_ = tx.QueryRow(`INSERT INTO comercialinformations (cost_sending, is_paid) VALUES ($1, false) RETURNING id`, payload.ShippingCost).Scan(&comID)
	_ = tx.QueryRow(`
		INSERT INTO receivers (tenant_id, name, lastname, phonenumber, email)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (tenant_id, LOWER(email)) DO UPDATE SET name = EXCLUDED.name, phonenumber = EXCLUDED.phonenumber
		RETURNING id
	`, tenantID, payload.CustomerName, payload.CustomerLast, payload.CustomerPhone, payload.CustomerEmail).Scan(&recID)

	err = tx.QueryRow(`
		INSERT INTO packages (tenant_id, numpackage, status, descriptioncontent, weight, declared_value, type_package, external_source, external_order_id, idaddresspackage, idcomercialinformation, idsender, idreceivers)
		VALUES ($1, $2, 'pendiente', $3, $4, $5, 'E-Commerce', $6, $7, $8, $9, $10, $11)
		RETURNING id
	`, tenantID, numPkg, payload.Description, payload.WeightKg, payload.TotalPrice, platform, extRef, addrID, comID, senderID, recID).Scan(&pkgID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "ingest_package_failed"})
	}
	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":    "Pedido e-commerce ingerido en ProTrack",
		"package_id": pkgID,
		"numpackage": numPkg,
		"platform":   platform,
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// MULTI-TENANT SAAS MANAGEMENT (Horizonte 4)
// ═══════════════════════════════════════════════════════════════════════════

func (h *B2BPlatformHandler) ListTenants(ctx fiber.Ctx) error {
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT t.id, t.name, t.slug, t.plan, t.monthly_package_limit, t.max_drivers, t.api_rate_limit, t.is_active, t.created_at,
		       (SELECT COUNT(*) FROM packages p WHERE p.tenant_id = t.id) AS used_packages,
		       (SELECT COUNT(*) FROM drivers d WHERE d.tenant_id = t.id) AS active_drivers
		FROM tenants t
		ORDER BY t.id ASC
	`)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id, pkgLim, drvLim, rateLim, usedPkgs, drvCount int
		var name, slug, plan string
		var active bool
		var created time.Time
		if rows.Scan(&id, &name, &slug, &plan, &pkgLim, &drvLim, &rateLim, &active, &created, &usedPkgs, &drvCount) == nil {
			list = append(list, fiber.Map{
				"id":                    id,
				"name":                  name,
				"slug":                  slug,
				"plan":                  plan,
				"monthly_package_limit": pkgLim,
				"max_drivers":           drvLim,
				"api_rate_limit":        rateLim,
				"is_active":             active,
				"used_packages":         usedPkgs,
				"active_drivers":        drvCount,
				"created_at":            created.Format(time.RFC3339),
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *B2BPlatformHandler) CreateTenant(ctx fiber.Ctx) error {
	var req struct {
		Name                string `json:"name"`
		Slug                string `json:"slug"`
		Plan                string `json:"plan"`
		MonthlyPackageLimit int    `json:"monthly_package_limit"`
		MaxDrivers          int    `json:"max_drivers"`
		AdminEmail          string `json:"admin_email,omitempty"`
		AdminPassword       string `json:"admin_password,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil || req.Name == "" || req.Slug == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "name y slug son obligatorios"})
	}
	if req.Plan == "" {
		req.Plan = "starter"
	}
	if req.MonthlyPackageLimit <= 0 {
		req.MonthlyPackageLimit = 5000
	}
	if req.MaxDrivers <= 0 {
		req.MaxDrivers = 25
	}

	var tid uint
	err := h.db.QueryRowContext(ctx.Context(), `
		INSERT INTO tenants (name, slug, plan, monthly_package_limit, max_drivers)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`, req.Name, strings.ToLower(strings.TrimSpace(req.Slug)), req.Plan, req.MonthlyPackageLimit, req.MaxDrivers).Scan(&tid)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "tenant_exists", "message": err.Error()})
	}

	if req.AdminEmail != "" && len(req.AdminPassword) >= 8 {
		if hash, err := utils.HashPassword(req.AdminPassword); err == nil {
			_, _ = h.db.Exec(`
				INSERT INTO users (tenant_id, name, lastname, email, password, role)
				VALUES ($1, 'Admin', $2, $3, $4, 'admin')
			`, tid, req.Name, req.AdminEmail, hash)
		}
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":   "Operador SaaS (tenant) aprovisionado correctamente",
		"tenant_id": tid,
	})
}

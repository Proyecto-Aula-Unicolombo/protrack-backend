package saashandler

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"protrack-backend/internal/app/infrastructure/adapters/output/smtp"
	"protrack-backend/internal/app/infrastructure/adapters/ws"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/saas"
	"protrack-backend/internal/app/infrastructure/security"
	"protrack-backend/internal/middleware"
	"protrack-backend/internal/utils"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type SaaSHandler struct {
	db          *sql.DB
	cfg         *config.Config
	emailSender *smtp.EmailSender
	hub         *ws.Hub
}

func NewSaaSHandler(db *sql.DB, cfg *config.Config, emailSender *smtp.EmailSender, hub *ws.Hub) *SaaSHandler {
	return &SaaSHandler{db: db, cfg: cfg, emailSender: emailSender, hub: hub}
}

func (h *SaaSHandler) encryptionKey() string {
	return h.cfg.JWTSecret
}

// ═══════════════════════════════════════════════════════════════════════════
// PUBLIC: PLANES SAAS, BRANDING POR SLUG/DOMINIO Y ONBOARDING SELF-SERVICE
// ═══════════════════════════════════════════════════════════════════════════

func (h *SaaSHandler) ListPublicPlans(ctx fiber.Ctx) error {
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT code, name, description, monthly_price_cop, annual_price_cop,
		       monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, features
		FROM saas_plans
		WHERE is_public = true
		ORDER BY monthly_price_cop ASC
	`)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "plans_fetch_failed"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var code, name, desc string
		var mp, ap float64
		var pkgLim, drvLim, rateLim, storLim int
		var featRaw []byte
		if rows.Scan(&code, &name, &desc, &mp, &ap, &pkgLim, &drvLim, &rateLim, &storLim, &featRaw) == nil {
			feat := map[string]interface{}{}
			_ = json.Unmarshal(featRaw, &feat)
			list = append(list, fiber.Map{
				"code":                  code,
				"name":                  name,
				"description":           desc,
				"monthly_price_cop":     mp,
				"annual_price_cop":      ap,
				"monthly_package_limit": pkgLim,
				"max_drivers":           drvLim,
				"api_rate_limit":        rateLim,
				"storage_limit_mb":      storLim,
				"features":              feat,
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *SaaSHandler) GetPublicBranding(ctx fiber.Ctx) error {
	slug := strings.TrimSpace(ctx.Params("slug"))
	domain := strings.TrimSpace(ctx.Query("domain"))

	var (
		id                                      uint
		name, outSlug, primary, secondary, logo string
		supportEmail, supportPhone              string
		active                                  bool
	)
	var err error
	if slug != "" {
		err = h.db.QueryRowContext(ctx.Context(), `
			SELECT id, name, slug, COALESCE(logo_url, ''), COALESCE(primary_color, '#0B5FFF'),
			       COALESCE(secondary_color, '#0F172A'), COALESCE(support_email, ''), COALESCE(support_phone, ''), is_active
			FROM tenants WHERE LOWER(slug) = LOWER($1) LIMIT 1
		`, slug).Scan(&id, &name, &outSlug, &logo, &primary, &secondary, &supportEmail, &supportPhone, &active)
	} else if domain != "" {
		err = h.db.QueryRowContext(ctx.Context(), `
			SELECT id, name, slug, COALESCE(logo_url, ''), COALESCE(primary_color, '#0B5FFF'),
			       COALESCE(secondary_color, '#0F172A'), COALESCE(support_email, ''), COALESCE(support_phone, ''), is_active
			FROM tenants WHERE LOWER(custom_domain) = LOWER($1) LIMIT 1
		`, domain).Scan(&id, &name, &outSlug, &logo, &primary, &secondary, &supportEmail, &supportPhone, &active)
	} else {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "missing_slug_or_domain"})
	}
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "tenant_not_found"})
	}
	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"id":              id,
			"name":            name,
			"slug":            outSlug,
			"logo_url":        logo,
			"primary_color":   primary,
			"secondary_color": secondary,
			"support_email":   supportEmail,
			"support_phone":   supportPhone,
			"is_active":       active,
		},
	})
}

// RegisterCompany enables self-service SaaS onboarding with a 14-day trial.
func (h *SaaSHandler) RegisterCompany(ctx fiber.Ctx) error {
	var req struct {
		CompanyName   string `json:"company_name"`
		Slug          string `json:"slug"`
		Plan          string `json:"plan"`
		TaxID         string `json:"tax_id"`
		AdminName     string `json:"admin_name"`
		AdminLastName string `json:"admin_last_name"`
		AdminEmail    string `json:"admin_email"`
		AdminPassword string `json:"admin_password"`
		Phone         string `json:"phone"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	req.CompanyName = strings.TrimSpace(req.CompanyName)
	req.Slug = sanitizeSlug(req.Slug)
	req.AdminEmail = strings.ToLower(strings.TrimSpace(req.AdminEmail))
	if req.CompanyName == "" || req.Slug == "" || req.AdminName == "" || req.AdminEmail == "" || len(req.AdminPassword) < 8 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "company_name, slug, admin_name, admin_email y admin_password (min 8) son obligatorios",
		})
	}
	if req.AdminLastName == "" {
		req.AdminLastName = "Admin"
	}
	planCode := strings.ToLower(strings.TrimSpace(req.Plan))
	if planCode == "" {
		planCode = "starter"
	}

	var pkgLim, drvLim, rateLim, storLim int
	var priceCop float64
	var featRaw []byte
	if err := h.db.QueryRowContext(ctx.Context(), `
		SELECT monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, monthly_price_cop, features
		FROM saas_plans WHERE code = $1
	`, planCode).Scan(&pkgLim, &drvLim, &rateLim, &storLim, &priceCop, &featRaw); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_plan", "message": "Plan no válido (starter, growth, enterprise)"})
	}

	hash, err := utils.HashPassword(req.AdminPassword)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "hash_error"})
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	trialEnd := time.Now().UTC().Add(14 * 24 * time.Hour)
	prefix := strings.ToUpper(req.Slug)
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}

	var tenantID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO tenants (
			name, slug, plan, tax_id, support_email, support_phone, coordinator_email,
			package_prefix, monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb,
			trial_ends_at, features, is_active
		) VALUES ($1,$2,$3,$4,$5,$6,$5,$7,$8,$9,$10,$11,$12,$13,true)
		RETURNING id
	`, req.CompanyName, req.Slug, planCode, req.TaxID, req.AdminEmail, req.Phone, prefix,
		pkgLim, drvLim, rateLim, storLim, trialEnd, featRaw).Scan(&tenantID)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "tenant_exists", "message": "Ya existe una empresa con ese slug"})
	}

	var userID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO users (tenant_id, name, lastname, email, password, role, is_active)
		VALUES ($1, $2, $3, $4, $5, 'admin', true)
		RETURNING id
	`, tenantID, req.AdminName, req.AdminLastName, req.AdminEmail, hash).Scan(&userID)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "email_exists", "message": "Ya existe una cuenta con ese correo"})
	}

	_, _ = tx.ExecContext(ctx.Context(), `
		INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop, current_period_end)
		VALUES ($1, $2, 'trialing', 'monthly', $3, $4)
	`, tenantID, planCode, priceCop, trialEnd)

	_, _ = tx.ExecContext(ctx.Context(), `
		INSERT INTO tenant_storage_usage (tenant_id, used_bytes, file_count) VALUES ($1, 0, 0)
	`, tenantID)

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":       "Empresa registrada correctamente con 14 días de prueba",
		"tenant_id":     tenantID,
		"slug":          req.Slug,
		"admin_user_id": userID,
		"plan":          planCode,
		"trial_ends_at": trialEnd.Format(time.RFC3339),
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// PASSWORD RESET & INVITATION ACCEPTANCE (PUBLIC)
// ═══════════════════════════════════════════════════════════════════════════

func (h *SaaSHandler) ForgotPassword(ctx fiber.Ctx) error {
	var req struct {
		Email string `json:"email"`
	}
	if err := ctx.Bind().Body(&req); err != nil || strings.TrimSpace(req.Email) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "email_required"})
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))

	var userID, tenantID uint
	err := h.db.QueryRowContext(ctx.Context(), `SELECT id, tenant_id FROM users WHERE LOWER(email) = $1 AND is_active = true`, email).Scan(&userID, &tenantID)
	if err == nil {
		rawToken, err := security.GenerateSecureToken("rst", 24)
		if err == nil {
			exp := time.Now().UTC().Add(1 * time.Hour)
			_, _ = h.db.ExecContext(ctx.Context(), `
				INSERT INTO password_resets (user_id, tenant_id, token_hash, expires_at)
				VALUES ($1, $2, $3, $4)
			`, userID, tenantID, security.HashToken(rawToken), exp)

			if h.emailSender != nil {
				resetURL := fmt.Sprintf("%s/reset-password?token=%s", h.cfg.PublicBaseURL, rawToken)
				body := fmt.Sprintf("<p>Solicitaste restablecer tu contraseña en ProTrack.</p><p><a href=\"%s\">Restablecer contraseña</a> (válido por 1 hora).</p>", resetURL)
				go func() {
					_ = h.emailSender.SendRawHTML(email, "Recuperación de contraseña - ProTrack", body)
				}()
			}
		}
	}
	// Always return 200 to prevent user enumeration
	return ctx.JSON(fiber.Map{"message": "Si el correo existe, recibirás un enlace para restablecer tu contraseña."})
}

func (h *SaaSHandler) ResetPassword(ctx fiber.Ctx) error {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if err := ctx.Bind().Body(&req); err != nil || req.Token == "" || len(req.NewPassword) < 8 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "token y new_password (mínimo 8 caracteres) son requeridos",
		})
	}
	tokenHash := security.HashToken(strings.TrimSpace(req.Token))
	var resetID int64
	var userID uint
	var expiresAt time.Time
	var usedAt sql.NullTime
	err := h.db.QueryRowContext(ctx.Context(), `
		SELECT id, user_id, expires_at, used_at FROM password_resets WHERE token_hash = $1
	`, tokenHash).Scan(&resetID, &userID, &expiresAt, &usedAt)
	if err != nil || usedAt.Valid || time.Now().UTC().After(expiresAt) {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_or_expired_token", "message": "Token inválido o expirado"})
	}

	hash, err := utils.HashPassword(req.NewPassword)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "hash_error"})
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	_, _ = tx.ExecContext(ctx.Context(), `UPDATE users SET password = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`, hash, userID)
	_, _ = tx.ExecContext(ctx.Context(), `UPDATE password_resets SET used_at = CURRENT_TIMESTAMP WHERE id = $1`, resetID)
	_, _ = tx.ExecContext(ctx.Context(), `UPDATE refresh_tokens SET revoked_at = CURRENT_TIMESTAMP WHERE user_id = $1 AND revoked_at IS NULL`, userID)

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}
	middleware.InvalidateUserAuthCache(userID)
	return ctx.JSON(fiber.Map{"message": "Contraseña actualizada correctamente. Ya puedes iniciar sesión."})
}

func (h *SaaSHandler) AcceptInvitation(ctx fiber.Ctx) error {
	var req struct {
		Token       string `json:"token"`
		Name        string `json:"name"`
		LastName    string `json:"last_name"`
		Password    string `json:"password"`
		PhoneNumber string `json:"phone_number,omitempty"`
		License     string `json:"num_licence,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil || req.Token == "" || req.Name == "" || len(req.Password) < 8 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_input",
			"message": "token, name y password (min 8) son obligatorios",
		})
	}
	if req.LastName == "" {
		req.LastName = "."
	}

	tokenHash := security.HashToken(strings.TrimSpace(req.Token))
	var invID, tenantID uint
	var email, role string
	var expiresAt time.Time
	var acceptedAt sql.NullTime
	err := h.db.QueryRowContext(ctx.Context(), `
		SELECT id, tenant_id, email, role, expires_at, accepted_at
		FROM tenant_invitations WHERE token_hash = $1
	`, tokenHash).Scan(&invID, &tenantID, &email, &role, &expiresAt, &acceptedAt)
	if err != nil || acceptedAt.Valid || time.Now().UTC().After(expiresAt) {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_or_expired_invitation"})
	}

	hash, err := utils.HashPassword(req.Password)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "hash_error"})
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var userID uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO users (tenant_id, name, lastname, email, password, role, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, true)
		RETURNING id
	`, tenantID, req.Name, req.LastName, email, hash, role).Scan(&userID)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "email_exists", "message": "El correo ya está registrado"})
	}
	if role == "driver" && req.License != "" {
		_, _ = tx.ExecContext(ctx.Context(), `
			INSERT INTO drivers (tenant_id, iduser, phonenumber, license, is_active)
			VALUES ($1, $2, $3, $4, true)
		`, tenantID, userID, req.PhoneNumber, req.License)
	}
	_, _ = tx.ExecContext(ctx.Context(), `UPDATE tenant_invitations SET accepted_at = CURRENT_TIMESTAMP WHERE id = $1`, invID)

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}
	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":   "Invitación aceptada. Ya puedes iniciar sesión.",
		"user_id":   userID,
		"tenant_id": tenantID,
		"role":      role,
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// SUPERADMIN ONLY: CICLO DE VIDA COMPLETO DE TENANTS Y MÉTRICAS GLOBALES
// ═══════════════════════════════════════════════════════════════════════════

func (h *SaaSHandler) ListTenants(ctx fiber.Ctx) error {
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT t.id, t.name, t.slug, t.plan, t.monthly_package_limit, t.max_drivers, t.api_rate_limit,
		       COALESCE(t.storage_limit_mb, 10240), t.is_active, COALESCE(t.custom_domain, ''),
		       COALESCE(t.coordinator_email, ''), COALESCE(t.currency, 'COP'), COALESCE(t.tax_rate, 0.19),
		       COALESCE(t.package_prefix, 'PTK'), COALESCE(t.suspended_reason, ''), t.created_at,
		       (SELECT COUNT(*) FROM packages p WHERE p.tenant_id = t.id) AS total_packages,
		       (SELECT COUNT(*) FROM packages p WHERE p.tenant_id = t.id AND p.created_at >= date_trunc('month', CURRENT_TIMESTAMP)) AS month_packages,
		       (SELECT COUNT(*) FROM drivers d WHERE d.tenant_id = t.id AND d.is_active = true) AS active_drivers,
		       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id) AS total_users,
		       COALESCE((SELECT used_bytes FROM tenant_storage_usage su WHERE su.tenant_id = t.id), 0) AS used_bytes
		FROM tenants t
		ORDER BY t.id ASC
	`)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id, pkgLim, drvLim, rateLim, storLim, totalPkgs, monthPkgs, drvCount, userCount int
		var usedBytes int64
		var name, slug, plan, domain, coordEmail, curr, prefix, suspReason string
		var taxRate float64
		var active bool
		var created time.Time
		if rows.Scan(&id, &name, &slug, &plan, &pkgLim, &drvLim, &rateLim, &storLim, &active, &domain,
			&coordEmail, &curr, &taxRate, &prefix, &suspReason, &created,
			&totalPkgs, &monthPkgs, &drvCount, &userCount, &usedBytes) == nil {
			list = append(list, fiber.Map{
				"id":                    id,
				"name":                  name,
				"slug":                  slug,
				"plan":                  plan,
				"monthly_package_limit": pkgLim,
				"max_drivers":           drvLim,
				"api_rate_limit":        rateLim,
				"storage_limit_mb":      storLim,
				"is_active":             active,
				"custom_domain":         domain,
				"coordinator_email":     coordEmail,
				"currency":              curr,
				"tax_rate":              taxRate,
				"package_prefix":        prefix,
				"suspended_reason":      suspReason,
				"used_packages":         totalPkgs,
				"month_packages":        monthPkgs,
				"active_drivers":        drvCount,
				"total_users":           userCount,
				"used_storage_mb":       float64(usedBytes) / (1024 * 1024),
				"created_at":            created.Format(time.RFC3339),
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *SaaSHandler) GetPlatformStats(ctx fiber.Ctx) error {
	var totalTenants, activeTenants, totalUsers, totalDrivers, totalPackages, monthPackages int64
	var totalRevenue float64
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COUNT(*), COUNT(*) FILTER (WHERE is_active) FROM tenants`).Scan(&totalTenants, &activeTenants)
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COUNT(*) FROM users`).Scan(&totalUsers)
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COUNT(*) FROM drivers WHERE is_active = true`).Scan(&totalDrivers)
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE created_at >= date_trunc('month', CURRENT_TIMESTAMP))
		FROM packages
	`).Scan(&totalPackages, &monthPackages)
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COALESCE(SUM(price_cop), 0) FROM tenant_subscriptions WHERE status = 'active'`).Scan(&totalRevenue)

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"total_tenants":  totalTenants,
			"active_tenants": activeTenants,
			"total_users":    totalUsers,
			"total_drivers":  totalDrivers,
			"total_packages": totalPackages,
			"month_packages": monthPackages,
			"mrr_cop":        totalRevenue,
		},
	})
}

func (h *SaaSHandler) CreateTenant(ctx fiber.Ctx) error {
	var req struct {
		Name                string `json:"name"`
		Slug                string `json:"slug"`
		Plan                string `json:"plan"`
		MonthlyPackageLimit int    `json:"monthly_package_limit"`
		MaxDrivers          int    `json:"max_drivers"`
		APIRateLimit        int    `json:"api_rate_limit"`
		CoordinatorEmail    string `json:"coordinator_email,omitempty"`
		Currency            string `json:"currency,omitempty"`
		TaxRate             *float64 `json:"tax_rate,omitempty"`
		PackagePrefix       string `json:"package_prefix,omitempty"`
		AdminEmail          string `json:"admin_email,omitempty"`
		AdminPassword       string `json:"admin_password,omitempty"`
	}
	if err := ctx.Bind().Body(&req); err != nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Slug) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input", "message": "name y slug son obligatorios"})
	}
	slug := sanitizeSlug(req.Slug)
	planCode := strings.ToLower(strings.TrimSpace(req.Plan))
	if planCode == "" {
		planCode = "starter"
	}

	var pPkg, pDrv, pRate, pStor int
	var pPrice float64
	var pFeat []byte
	if err := h.db.QueryRowContext(ctx.Context(), `
		SELECT monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, monthly_price_cop, features
		FROM saas_plans WHERE code = $1
	`, planCode).Scan(&pPkg, &pDrv, &pRate, &pStor, &pPrice, &pFeat); err != nil {
		pPkg, pDrv, pRate, pStor = 5000, 25, 60, 2048
		pFeat = []byte(`{"vrp_routing":false,"omnichannel":false,"ecommerce":true,"b2b_portal":true,"custom_domain":false,"audit_export":false}`)
	}
	if req.MonthlyPackageLimit > 0 {
		pPkg = req.MonthlyPackageLimit
	}
	if req.MaxDrivers > 0 {
		pDrv = req.MaxDrivers
	}
	if req.APIRateLimit > 0 {
		pRate = req.APIRateLimit
	}
	if req.Currency == "" {
		req.Currency = "COP"
	}
	taxRate := 0.19
	if req.TaxRate != nil {
		taxRate = *req.TaxRate
	}
	prefix := strings.ToUpper(strings.TrimSpace(req.PackagePrefix))
	if prefix == "" {
		prefix = strings.ToUpper(slug)
		if len(prefix) > 4 {
			prefix = prefix[:4]
		}
	}
	coordEmail := strings.TrimSpace(req.CoordinatorEmail)
	if coordEmail == "" {
		coordEmail = strings.TrimSpace(req.AdminEmail)
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var tid uint
	err = tx.QueryRowContext(ctx.Context(), `
		INSERT INTO tenants (name, slug, plan, monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb,
		                     coordinator_email, currency, tax_rate, package_prefix, features)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id
	`, req.Name, slug, planCode, pPkg, pDrv, pRate, pStor, coordEmail, req.Currency, taxRate, prefix, pFeat).Scan(&tid)
	if err != nil {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "tenant_exists", "message": err.Error()})
	}

	if req.AdminEmail != "" && len(req.AdminPassword) >= 8 {
		hash, err := utils.HashPassword(req.AdminPassword)
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "hash_error"})
		}
		if _, err := tx.ExecContext(ctx.Context(), `
			INSERT INTO users (tenant_id, name, lastname, email, password, role, is_active)
			VALUES ($1, 'Admin', $2, $3, $4, 'admin', true)
		`, tid, req.Name, strings.ToLower(strings.TrimSpace(req.AdminEmail)), hash); err != nil {
			return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "admin_email_exists", "message": "El correo del admin inicial ya existe"})
		}
	}

	_, _ = tx.ExecContext(ctx.Context(), `
		INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop)
		VALUES ($1, $2, 'active', 'monthly', $3)
	`, tid, planCode, pPrice)
	_, _ = tx.ExecContext(ctx.Context(), `INSERT INTO tenant_storage_usage (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`, tid)

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}

	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":   "Operador SaaS (tenant) aprovisionado correctamente",
		"tenant_id": tid,
		"slug":      slug,
	})
}

func (h *SaaSHandler) UpdateTenant(ctx fiber.Ctx) error {
	tid, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || tid == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	var req struct {
		Name                *string  `json:"name"`
		Plan                *string  `json:"plan"`
		SyncPlanLimits      *bool    `json:"sync_plan_limits"`
		MonthlyPackageLimit *int     `json:"monthly_package_limit"`
		MaxDrivers          *int     `json:"max_drivers"`
		APIRateLimit        *int     `json:"api_rate_limit"`
		StorageLimitMB      *int     `json:"storage_limit_mb"`
		CustomDomain        *string  `json:"custom_domain"`
		CoordinatorEmail    *string  `json:"coordinator_email"`
		Currency            *string  `json:"currency"`
		TaxRate             *float64 `json:"tax_rate"`
		PackagePrefix       *string  `json:"package_prefix"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	// Auto-sync limits, features and subscription when plan changes (unless caller explicitly opted out)
	shouldSync := req.Plan != nil && strings.TrimSpace(*req.Plan) != "" && (req.SyncPlanLimits == nil || *req.SyncPlanLimits)
	var syncedFeatures []byte
	if shouldSync {
		planCode := strings.ToLower(strings.TrimSpace(*req.Plan))
		var pPkg, pDrv, pRate, pStor int
		var pPrice float64
		if err := h.db.QueryRowContext(ctx.Context(), `
			SELECT monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, monthly_price_cop, features
			FROM saas_plans WHERE code = $1
		`, planCode).Scan(&pPkg, &pDrv, &pRate, &pStor, &pPrice, &syncedFeatures); err != nil {
			return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_plan"})
		}
		if req.MonthlyPackageLimit == nil {
			req.MonthlyPackageLimit = &pPkg
		}
		if req.MaxDrivers == nil {
			req.MaxDrivers = &pDrv
		}
		if req.APIRateLimit == nil {
			req.APIRateLimit = &pRate
		}
		if req.StorageLimitMB == nil {
			req.StorageLimitMB = &pStor
		}
		_, _ = h.db.ExecContext(ctx.Context(), `
			INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop, current_period_end)
			VALUES ($1, $2, 'active', 'monthly', $3, CURRENT_TIMESTAMP + INTERVAL '30 days')
			ON CONFLICT (tenant_id) DO UPDATE SET
				plan_code = EXCLUDED.plan_code,
				price_cop = EXCLUDED.price_cop,
				updated_at = CURRENT_TIMESTAMP
		`, tid, planCode, pPrice)
		req.Plan = &planCode
	}

	_, err = h.db.ExecContext(ctx.Context(), `
		UPDATE tenants SET
			name = COALESCE($1, name),
			plan = COALESCE($2, plan),
			monthly_package_limit = COALESCE($3, monthly_package_limit),
			max_drivers = COALESCE($4, max_drivers),
			api_rate_limit = COALESCE($5, api_rate_limit),
			storage_limit_mb = COALESCE($6, storage_limit_mb),
			custom_domain = COALESCE($7, custom_domain),
			coordinator_email = COALESCE($8, coordinator_email),
			currency = COALESCE($9, currency),
			tax_rate = COALESCE($10, tax_rate),
			package_prefix = COALESCE($11, package_prefix),
			features = COALESCE($12, features),
			updated_at = CURRENT_TIMESTAMP
		WHERE id = $13
	`, req.Name, req.Plan, req.MonthlyPackageLimit, req.MaxDrivers, req.APIRateLimit, req.StorageLimitMB,
		req.CustomDomain, req.CoordinatorEmail, req.Currency, req.TaxRate, req.PackagePrefix,
		nullableJSON(syncedFeatures), tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_failed", "message": err.Error()})
	}
	middleware.InvalidateTenantAuthCache(uint(tid))
	return ctx.JSON(fiber.Map{"message": "Tenant actualizado correctamente", "plan_synced": shouldSync})
}

func (h *SaaSHandler) ToggleTenantStatus(ctx fiber.Ctx) error {
	tid, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || tid == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	if tid == 1 {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "cannot_suspend_root", "message": "No puedes suspender el tenant raíz de la plataforma"})
	}
	var req struct {
		IsActive bool   `json:"is_active"`
		Reason   string `json:"reason"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	if req.IsActive {
		_, err = h.db.ExecContext(ctx.Context(), `
			UPDATE tenants SET is_active = true, suspended_at = NULL, suspended_reason = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = $1
		`, tid)
	} else {
		_, err = h.db.ExecContext(ctx.Context(), `
			UPDATE tenants SET is_active = false, suspended_at = CURRENT_TIMESTAMP, suspended_reason = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1
		`, tid, req.Reason)
		_, _ = h.db.ExecContext(ctx.Context(), `UPDATE refresh_tokens SET revoked_at = CURRENT_TIMESTAMP WHERE tenant_id = $1 AND revoked_at IS NULL`, tid)
		if h.hub != nil {
			h.hub.DisconnectTenant(uint(tid))
		}
	}
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "status_update_failed"})
	}
	middleware.InvalidateTenantAuthCache(uint(tid))
	return ctx.JSON(fiber.Map{"message": "Estado de empresa actualizado", "is_active": req.IsActive})
}

// ExportOwnTenantData exports the authenticated caller's own tenant data (Ley 1581 portability).
func (h *SaaSHandler) ExportOwnTenantData(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	return h.exportTenantByID(ctx, tid)
}

// ExportTenantData exports a tenant's operational data as JSON (Ley 1581 portability / offboarding).
func (h *SaaSHandler) ExportTenantData(ctx fiber.Ctx) error {
	tid, err := strconv.ParseUint(ctx.Params("id"), 10, 32)
	if err != nil || tid == 0 {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_id"})
	}
	if !middleware.IsSuperAdmin(ctx) && middleware.GetTenantID(ctx) != uint(tid) {
		return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden"})
	}
	return h.exportTenantByID(ctx, uint(tid))
}

func (h *SaaSHandler) exportTenantByID(ctx fiber.Ctx, tid uint) error {
	result := fiber.Map{"tenant_id": tid, "exported_at": time.Now().UTC().Format(time.RFC3339)}
	queryJSON := func(table, extraCond string) json.RawMessage {
		var raw []byte
		q := fmt.Sprintf(`SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT * FROM %s WHERE tenant_id = $1 %s) t`, table, extraCond)
		if err := h.db.QueryRowContext(ctx.Context(), q, tid).Scan(&raw); err != nil {
			return json.RawMessage("[]")
		}
		return raw
	}
	result["users"] = json.RawMessage(h.exportSafeUsers(ctx, tid))
	result["drivers"] = queryJSON("drivers", "")
	result["vehicles"] = queryJSON("vehicles", "")
	result["senders"] = queryJSON("senders", "")
	result["receivers"] = queryJSON("receivers", "")
	result["orders"] = queryJSON("orders", "")
	result["packages"] = queryJSON("packages", "")
	result["incidents"] = queryJSON("incidents", "")
	result["invoices"] = queryJSON("invoices", "")
	result["audit_logs"] = queryJSON("audit_logs", "ORDER BY created_at DESC LIMIT 1000")

	ctx.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="protrack_tenant_%d_export.json"`, tid))
	return ctx.JSON(result)
}

func (h *SaaSHandler) exportSafeUsers(ctx fiber.Ctx, tid uint) []byte {
	var raw []byte
	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT COALESCE(json_agg(t), '[]'::json)
		FROM (SELECT id, tenant_id, name, lastname, email, role, is_active, created_at FROM users WHERE tenant_id = $1) t
	`, tid).Scan(&raw)
	if len(raw) == 0 {
		return []byte("[]")
	}
	return raw
}

// ═══════════════════════════════════════════════════════════════════════════
// TENANT ADMIN: CONFIGURACIÓN, BRANDING, INTEGRACIONES, INVITACIONES, BILLING
// ═══════════════════════════════════════════════════════════════════════════

func (h *SaaSHandler) GetOwnTenantSettings(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var (
		name, slug, plan, logo, primary, secondary, domain          string
		supportEmail, supportPhone, coordEmail, taxID, addr         string
		tz, curr, prefix                                            string
		taxRate, defLat, defLng                                     float64
		pkgLim, drvLim, rateLim, storLim                            int
		active                                                      bool
		featRaw                                                     []byte
	)
	err = h.db.QueryRowContext(ctx.Context(), `
		SELECT name, slug, plan, COALESCE(logo_url, ''), COALESCE(primary_color, '#0B5FFF'),
		       COALESCE(secondary_color, '#0F172A'), COALESCE(custom_domain, ''),
		       COALESCE(support_email, ''), COALESCE(support_phone, ''), COALESCE(coordinator_email, ''),
		       COALESCE(tax_id, ''), COALESCE(address, ''), COALESCE(timezone, 'America/Bogota'),
		       COALESCE(currency, 'COP'), COALESCE(tax_rate, 0.19), COALESCE(default_lat, 10.3910),
		       COALESCE(default_lng, -75.4794), COALESCE(package_prefix, 'PTK'),
		       monthly_package_limit, max_drivers, api_rate_limit, COALESCE(storage_limit_mb, 10240),
		       is_active, COALESCE(features, '{}'::jsonb)
		FROM tenants WHERE id = $1
	`, tid).Scan(&name, &slug, &plan, &logo, &primary, &secondary, &domain,
		&supportEmail, &supportPhone, &coordEmail, &taxID, &addr, &tz, &curr, &taxRate,
		&defLat, &defLng, &prefix, &pkgLim, &drvLim, &rateLim, &storLim, &active, &featRaw)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "tenant_not_found"})
	}
	features := map[string]interface{}{}
	_ = json.Unmarshal(featRaw, &features)

	var monthPkgs, activeDrv int
	var usedBytes int64
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COUNT(*) FROM packages WHERE tenant_id = $1 AND created_at >= date_trunc('month', CURRENT_TIMESTAMP)`, tid).Scan(&monthPkgs)
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COUNT(*) FROM drivers WHERE tenant_id = $1 AND is_active = true`, tid).Scan(&activeDrv)
	_ = h.db.QueryRowContext(ctx.Context(), `SELECT COALESCE(used_bytes, 0) FROM tenant_storage_usage WHERE tenant_id = $1`, tid).Scan(&usedBytes)

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"id":                    tid,
			"name":                  name,
			"slug":                  slug,
			"plan":                  plan,
			"logo_url":              logo,
			"primary_color":         primary,
			"secondary_color":       secondary,
			"custom_domain":         domain,
			"support_email":         supportEmail,
			"support_phone":         supportPhone,
			"coordinator_email":     coordEmail,
			"tax_id":                taxID,
			"address":               addr,
			"timezone":              tz,
			"currency":              curr,
			"tax_rate":              taxRate,
			"default_lat":           defLat,
			"default_lng":           defLng,
			"package_prefix":        prefix,
			"monthly_package_limit": pkgLim,
			"max_drivers":           drvLim,
			"api_rate_limit":        rateLim,
			"storage_limit_mb":      storLim,
			"is_active":             active,
			"features":              features,
			"usage": fiber.Map{
				"month_packages":  monthPkgs,
				"active_drivers":  activeDrv,
				"used_storage_mb": float64(usedBytes) / (1024 * 1024),
			},
		},
	})
}

func (h *SaaSHandler) UpdateOwnTenantSettings(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var req struct {
		Name             *string  `json:"name"`
		LogoURL          *string  `json:"logo_url"`
		PrimaryColor     *string  `json:"primary_color"`
		SecondaryColor   *string  `json:"secondary_color"`
		CustomDomain     *string  `json:"custom_domain"`
		SupportEmail     *string  `json:"support_email"`
		SupportPhone     *string  `json:"support_phone"`
		CoordinatorEmail *string  `json:"coordinator_email"`
		TaxID            *string  `json:"tax_id"`
		Address          *string  `json:"address"`
		Timezone         *string  `json:"timezone"`
		Currency         *string  `json:"currency"`
		TaxRate          *float64 `json:"tax_rate"`
		DefaultLat       *float64 `json:"default_lat"`
		DefaultLng       *float64 `json:"default_lng"`
		PackagePrefix    *string  `json:"package_prefix"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	// Custom domain requires Enterprise feature flag
	if req.CustomDomain != nil && strings.TrimSpace(*req.CustomDomain) != "" && !middleware.IsSuperAdmin(ctx) {
		if !saas.NewQuotaService(h.db).HasFeature(ctx.Context(), tid, "custom_domain") {
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":         "feature_disabled",
				"feature":       "custom_domain",
				"required_plan": "enterprise",
				"message":       "El dominio propio requiere el plan ENTERPRISE.",
			})
		}
	}
	_, err = h.db.ExecContext(ctx.Context(), `
		UPDATE tenants SET
			name = COALESCE($1, name),
			logo_url = COALESCE($2, logo_url),
			primary_color = COALESCE($3, primary_color),
			secondary_color = COALESCE($4, secondary_color),
			custom_domain = COALESCE($5, custom_domain),
			support_email = COALESCE($6, support_email),
			support_phone = COALESCE($7, support_phone),
			coordinator_email = COALESCE($8, coordinator_email),
			tax_id = COALESCE($9, tax_id),
			address = COALESCE($10, address),
			timezone = COALESCE($11, timezone),
			currency = COALESCE($12, currency),
			tax_rate = COALESCE($13, tax_rate),
			default_lat = COALESCE($14, default_lat),
			default_lng = COALESCE($15, default_lng),
			package_prefix = COALESCE($16, package_prefix),
			updated_at = CURRENT_TIMESTAMP
		WHERE id = $17
	`, req.Name, req.LogoURL, req.PrimaryColor, req.SecondaryColor, req.CustomDomain,
		req.SupportEmail, req.SupportPhone, req.CoordinatorEmail, req.TaxID, req.Address,
		req.Timezone, req.Currency, req.TaxRate, req.DefaultLat, req.DefaultLng, req.PackagePrefix, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "update_failed"})
	}
	return ctx.JSON(fiber.Map{"message": "Configuración de empresa actualizada"})
}

func (h *SaaSHandler) ListTenantIntegrations(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT provider, config, (secrets_encrypted IS NOT NULL AND secrets_encrypted <> '') AS has_secrets, is_active, updated_at
		FROM tenant_integrations WHERE tenant_id = $1 ORDER BY provider ASC
	`, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var prov string
		var cfgRaw []byte
		var hasSecrets, active bool
		var updatedAt time.Time
		if rows.Scan(&prov, &cfgRaw, &hasSecrets, &active, &updatedAt) == nil {
			cfgMap := map[string]interface{}{}
			_ = json.Unmarshal(cfgRaw, &cfgMap)
			list = append(list, fiber.Map{
				"provider":    prov,
				"config":      cfgMap,
				"has_secrets": hasSecrets,
				"is_active":   active,
				"updated_at":  updatedAt.Format(time.RFC3339),
			})
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *SaaSHandler) UpsertTenantIntegration(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var req struct {
		Provider string                 `json:"provider"`
		Config   map[string]interface{} `json:"config"`
		Secrets  map[string]string      `json:"secrets"`
		IsActive *bool                  `json:"is_active"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	prov := strings.ToLower(strings.TrimSpace(req.Provider))
	valid := map[string]bool{"smtp": true, "whatsapp": true, "twilio": true, "fcm": true, "wompi": true, "stripe": true, "google_maps": true}
	if !valid[prov] {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_provider"})
	}
	cfgBytes, _ := json.Marshal(req.Config)
	if len(cfgBytes) == 0 {
		cfgBytes = []byte("{}")
	}
	var encSecrets *string
	if len(req.Secrets) > 0 {
		secBytes, _ := json.Marshal(req.Secrets)
		enc, err := security.EncryptAESGCM(string(secBytes), h.encryptionKey())
		if err != nil {
			return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "encrypt_failed"})
		}
		encSecrets = &enc
	}
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	_, err = h.db.ExecContext(ctx.Context(), `
		INSERT INTO tenant_integrations (tenant_id, provider, config, secrets_encrypted, is_active, updated_at)
		VALUES ($1, $2, $3, $4, $5, CURRENT_TIMESTAMP)
		ON CONFLICT (tenant_id, provider) DO UPDATE SET
			config = EXCLUDED.config,
			secrets_encrypted = COALESCE(EXCLUDED.secrets_encrypted, tenant_integrations.secrets_encrypted),
			is_active = EXCLUDED.is_active,
			updated_at = CURRENT_TIMESTAMP
	`, tid, prov, cfgBytes, encSecrets, isActive)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "save_integration_failed"})
	}
	return ctx.JSON(fiber.Map{"message": "Integración guardada con secretos cifrados (AES-256-GCM)"})
}

func (h *SaaSHandler) ListInvitations(ctx fiber.Ctx) error {
	tid, isGlobal := middleware.FilterTenantID(ctx)
	rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT id, tenant_id, email, role, expires_at, accepted_at, created_at
		FROM tenant_invitations
		WHERE ($1::boolean = true OR tenant_id = $2)
		ORDER BY created_at DESC LIMIT 100
	`, isGlobal, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}
	defer rows.Close()

	list := make([]fiber.Map, 0)
	for rows.Next() {
		var id, t uint
		var email, role string
		var exp, created time.Time
		var accepted sql.NullTime
		if rows.Scan(&id, &t, &email, &role, &exp, &accepted, &created) == nil {
			item := fiber.Map{
				"id":         id,
				"tenant_id":  t,
				"email":      email,
				"role":       role,
				"expires_at": exp.Format(time.RFC3339),
				"created_at": created.Format(time.RFC3339),
				"accepted":   accepted.Valid,
			}
			if accepted.Valid {
				item["accepted_at"] = accepted.Time.Format(time.RFC3339)
			}
			list = append(list, item)
		}
	}
	return ctx.JSON(fiber.Map{"data": list})
}

func (h *SaaSHandler) CreateInvitation(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := ctx.Bind().Body(&req); err != nil || strings.TrimSpace(req.Email) == "" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_input"})
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role != "admin" && role != "coord" && role != "driver" && role != "sender" {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_role"})
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	rawToken, err := security.GenerateSecureToken("inv", 24)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "token_error"})
	}
	exp := time.Now().UTC().Add(72 * time.Hour)
	var invID uint
	err = h.db.QueryRowContext(ctx.Context(), `
		INSERT INTO tenant_invitations (tenant_id, email, role, token_hash, invited_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id
	`, tid, email, role, security.HashToken(rawToken), middleware.GetUserID(ctx), exp).Scan(&invID)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "invite_failed"})
	}
	inviteURL := fmt.Sprintf("%s/aceptar-invitacion?token=%s", h.cfg.PublicBaseURL, rawToken)
	if h.emailSender != nil {
		go func() {
			_ = h.emailSender.SendRawHTML(email, "Invitación a ProTrack", fmt.Sprintf("<p>Te han invitado como <b>%s</b>.</p><p><a href=\"%s\">Aceptar invitación</a></p>", role, inviteURL))
		}()
	}
	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":    "Invitación creada y enviada",
		"id":         invID,
		"invite_url": inviteURL,
		"expires_at": exp.Format(time.RFC3339),
	})
}

func (h *SaaSHandler) GetSubscription(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var plan, status, cycle string
	var price float64
	var start, end time.Time
	var cancelEnd bool
	err = h.db.QueryRowContext(ctx.Context(), `
		SELECT plan_code, status, billing_cycle, price_cop, current_period_start, current_period_end, cancel_at_period_end
		FROM tenant_subscriptions WHERE tenant_id = $1
	`, tid).Scan(&plan, &status, &cycle, &price, &start, &end, &cancelEnd)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ctx.JSON(fiber.Map{"data": nil})
		}
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "db_error"})
	}

	rows, _ := h.db.QueryContext(ctx.Context(), `
		SELECT id, invoice_number, plan_code, billing_cycle, total_amount, currency, status, COALESCE(checkout_url, ''), paid_at, created_at
		FROM saas_invoices WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT 24
	`, tid)
	invoices := make([]fiber.Map, 0)
	if rows != nil {
		for rows.Next() {
			var id int
			var invNum, pc, bc, curr, st, url string
			var tot float64
			var paidAt sql.NullTime
			var created time.Time
			if rows.Scan(&id, &invNum, &pc, &bc, &tot, &curr, &st, &url, &paidAt, &created) == nil {
				item := fiber.Map{
					"id": id, "invoice_number": invNum, "plan_code": pc, "billing_cycle": bc,
					"total_amount": tot, "currency": curr, "status": st, "checkout_url": url,
					"created_at": created.Format(time.RFC3339),
				}
				if paidAt.Valid {
					item["paid_at"] = paidAt.Time.Format(time.RFC3339)
				}
				invoices = append(invoices, item)
			}
		}
		_ = rows.Close()
	}

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"plan_code":            plan,
			"status":               status,
			"billing_cycle":        cycle,
			"price_cop":            price,
			"current_period_start": start.Format(time.RFC3339),
			"current_period_end":   end.Format(time.RFC3339),
			"cancel_at_period_end": cancelEnd,
			"invoices":             invoices,
		},
	})
}

func (h *SaaSHandler) ChangePlan(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	var req struct {
		PlanCode     string `json:"plan_code"`
		BillingCycle string `json:"billing_cycle"`
	}
	if err := ctx.Bind().Body(&req); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	cycle := strings.ToLower(strings.TrimSpace(req.BillingCycle))
	if cycle != "annual" {
		cycle = "monthly"
	}
	var mp, ap float64
	var pkgLim, drvLim, rateLim, storLim int
	var feat []byte
	if err := h.db.QueryRowContext(ctx.Context(), `
		SELECT monthly_price_cop, annual_price_cop, monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, features
		FROM saas_plans WHERE code = $1
	`, strings.ToLower(req.PlanCode)).Scan(&mp, &ap, &pkgLim, &drvLim, &rateLim, &storLim, &feat); err != nil {
		return ctx.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_plan"})
	}
	subtotal := mp
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	if cycle == "annual" {
		subtotal = ap
		periodEnd = time.Now().UTC().Add(365 * 24 * time.Hour)
	}
	tax := subtotal * 0.19
	total := subtotal + tax
	invNum := fmt.Sprintf("SAAS-%d-%d", tid, time.Now().UTC().Unix())
	checkoutURL := fmt.Sprintf("%s/configuracion/empresa?saas_invoice=%s", h.cfg.PublicBaseURL, invNum)
	if h.cfg.Payments.WompiPublicKey != "" {
		amountCents := int64(total * 100)
		sigRaw := fmt.Sprintf("%s%dCOP%s", invNum, amountCents, h.cfg.Payments.WompiIntegrity)
		sigHash := sha256.Sum256([]byte(sigRaw))
		base := h.cfg.Payments.WompiBaseURL
		if base == "" {
			base = "https://checkout.wompi.co/p"
		}
		checkoutURL = fmt.Sprintf(
			"%s/?public-key=%s&currency=COP&amount-in-cents=%d&reference=%s&signature:integrity=%s",
			strings.TrimRight(base, "/"), h.cfg.Payments.WompiPublicKey, amountCents, invNum, hex.EncodeToString(sigHash[:]),
		)
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	_, _ = tx.ExecContext(ctx.Context(), `
		INSERT INTO saas_invoices (tenant_id, invoice_number, plan_code, billing_cycle, period_start, period_end, subtotal, tax, total_amount, currency, status, checkout_url)
		VALUES ($1, $2, $3, $4, CURRENT_TIMESTAMP, $5, $6, $7, $8, 'COP', 'issued', $9)
	`, tid, invNum, strings.ToLower(req.PlanCode), cycle, periodEnd, subtotal, tax, total, checkoutURL)

	// Immediate activation only when called by superadmin; tenants pay via webhook to activate upgrade
	if middleware.IsSuperAdmin(ctx) {
		_, _ = tx.ExecContext(ctx.Context(), `
			UPDATE tenants SET plan = $1, monthly_package_limit = $2, max_drivers = $3, api_rate_limit = $4, storage_limit_mb = $5, features = $6, updated_at = CURRENT_TIMESTAMP
			WHERE id = $7
		`, strings.ToLower(req.PlanCode), pkgLim, drvLim, rateLim, storLim, feat, tid)
		_, _ = tx.ExecContext(ctx.Context(), `
			INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop, current_period_end)
			VALUES ($1, $2, 'active', $3, $4, $5)
			ON CONFLICT (tenant_id) DO UPDATE SET plan_code = EXCLUDED.plan_code, status = 'active', billing_cycle = EXCLUDED.billing_cycle,
			price_cop = EXCLUDED.price_cop, current_period_end = EXCLUDED.current_period_end, updated_at = CURRENT_TIMESTAMP
		`, tid, strings.ToLower(req.PlanCode), cycle, subtotal, periodEnd)
		middleware.InvalidateTenantAuthCache(tid)
	}

	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}
	return ctx.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":        "Solicitud de plan registrada",
		"invoice_number": invNum,
		"total_amount":   total,
		"checkout_url":   checkoutURL,
	})
}

// CancelSubscription marks the tenant's subscription to cancel at the end of the current period.
func (h *SaaSHandler) CancelSubscription(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	if tid == 1 {
		return ctx.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "cannot_cancel_root", "message": "No puedes cancelar la suscripción raíz"})
	}
	res, err := h.db.ExecContext(ctx.Context(), `
		UPDATE tenant_subscriptions
		SET cancel_at_period_end = true, updated_at = CURRENT_TIMESTAMP
		WHERE tenant_id = $1
	`, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "cancel_failed"})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "subscription_not_found"})
	}
	return ctx.JSON(fiber.Map{"message": "La suscripción se cancelará al finalizar el periodo actual", "cancel_at_period_end": true})
}

// ReactivateSubscription clears cancel_at_period_end on the tenant's subscription.
func (h *SaaSHandler) ReactivateSubscription(ctx fiber.Ctx) error {
	tid, err := middleware.WriteTenantID(ctx)
	if err != nil {
		return ctx.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing_tenant"})
	}
	res, err := h.db.ExecContext(ctx.Context(), `
		UPDATE tenant_subscriptions
		SET cancel_at_period_end = false, updated_at = CURRENT_TIMESTAMP
		WHERE tenant_id = $1
	`, tid)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "reactivate_failed"})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "subscription_not_found"})
	}
	return ctx.JSON(fiber.Map{"message": "Renovación automática reactivada", "cancel_at_period_end": false})
}

// PaymentWebhook verifies Wompi native, Stripe native, or custom HMAC webhook signatures
// and activates the tenant's SaaS subscription invoice atomically.
func (h *SaaSHandler) PaymentWebhook(ctx fiber.Ctx) error {
	event, err := saas.VerifyAndParsePaymentWebhook(
		h.cfg.Payments.WompiWebhookSecret,
		h.cfg.Payments.StripeWebhookSecret,
		h.cfg.Payments.WebhookSecret,
		func(k string) string { return ctx.Get(k) },
		ctx.Body(),
	)
	if err != nil {
		status := fiber.StatusUnauthorized
		if errors.Is(err, saas.ErrWebhookPayloadInvalid) {
			status = fiber.StatusBadRequest
		}
		return ctx.Status(status).JSON(fiber.Map{"error": err.Error()})
	}
	if event.Status != "paid" {
		return ctx.JSON(fiber.Map{"message": "Evento registrado sin activación", "status": event.Status, "gateway": event.Gateway})
	}

	tx, err := h.db.BeginTx(ctx.Context(), nil)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tx_error"})
	}
	defer tx.Rollback()

	var tid uint
	var planCode, cycle string
	var subtotal float64
	var pEnd time.Time
	err = tx.QueryRowContext(ctx.Context(), `
		UPDATE saas_invoices SET status = 'paid', gateway = $1, external_ref = $2, paid_at = CURRENT_TIMESTAMP
		WHERE invoice_number = $3 AND status <> 'paid'
		RETURNING tenant_id, plan_code, billing_cycle, subtotal, period_end
	`, event.Gateway, event.ExternalRef, event.InvoiceNumber).Scan(&tid, &planCode, &cycle, &subtotal, &pEnd)
	if err != nil {
		return ctx.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "invoice_not_found_or_paid"})
	}

	var pkgLim, drvLim, rateLim, storLim int
	var feat []byte
	if err := tx.QueryRowContext(ctx.Context(), `
		SELECT monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, features
		FROM saas_plans WHERE code = $1
	`, planCode).Scan(&pkgLim, &drvLim, &rateLim, &storLim, &feat); err == nil {
		_, _ = tx.ExecContext(ctx.Context(), `
			UPDATE tenants SET plan = $1, monthly_package_limit = $2, max_drivers = $3, api_rate_limit = $4,
			                   storage_limit_mb = $5, features = $6, is_active = true, suspended_at = NULL, suspended_reason = NULL, updated_at = CURRENT_TIMESTAMP
			WHERE id = $7
		`, planCode, pkgLim, drvLim, rateLim, storLim, feat, tid)
		_, _ = tx.ExecContext(ctx.Context(), `
			INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop, current_period_end, cancel_at_period_end, gateway, external_ref)
			VALUES ($1, $2, 'active', $3, $4, $5, false, $6, $7)
			ON CONFLICT (tenant_id) DO UPDATE SET plan_code = EXCLUDED.plan_code, status = 'active',
			billing_cycle = EXCLUDED.billing_cycle, price_cop = EXCLUDED.price_cop,
			current_period_end = EXCLUDED.current_period_end, cancel_at_period_end = false,
			gateway = EXCLUDED.gateway, external_ref = EXCLUDED.external_ref, updated_at = CURRENT_TIMESTAMP
		`, tid, planCode, cycle, subtotal, pEnd, event.Gateway, event.ExternalRef)
	}
	if err := tx.Commit(); err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "commit_failed"})
	}
	middleware.InvalidateTenantAuthCache(tid)
	return ctx.JSON(fiber.Map{"message": "Suscripción activada correctamente", "tenant_id": tid, "plan": planCode, "gateway": event.Gateway})
}

func nullableJSON(b []byte) interface{} {
	if len(b) == 0 {
		return nil
	}
	return b
}

func sanitizeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' || r == '_' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

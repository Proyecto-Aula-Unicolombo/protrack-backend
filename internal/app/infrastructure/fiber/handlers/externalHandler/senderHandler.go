package gateway

import (
	"errors"
	"protrack-backend/internal/externalServices/services"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type SenderHandler struct {
	apiKeyService *services.APIKeyService
}

func NewSenderHandler(apiKeyService *services.APIKeyService) *SenderHandler {
	return &SenderHandler{
		apiKeyService: apiKeyService,
	}
}

type RegisterSenderRequest struct {
	TenantSlug  string `json:"tenant_slug"`
	Name        string `json:"name"`
	Document    string `json:"document"`
	Address     string `json:"address"`
	PhoneNumber string `json:"phone_number"`
	Email       string `json:"email"`
}

func (h *SenderHandler) RegisterSender(c fiber.Ctx) error {
	var req RegisterSenderRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "invalid_request",
			"message": "Invalid request body",
		})
	}

	slug := strings.TrimSpace(req.TenantSlug)
	if slug == "" {
		slug = strings.TrimSpace(c.Get("X-Tenant-Slug"))
	}
	if slug == "" || req.Name == "" || req.Document == "" || req.Email == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":   "missing_fields",
			"message": "tenant_slug, name, document and email are required",
		})
	}

	tenantID, err := h.apiKeyService.ResolveTenantBySlug(slug)
	if err != nil {
		if errors.Is(err, services.ErrTenantNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
				"error":   "tenant_not_found",
				"message": "La empresa operadora indicada no existe",
			})
		}
		if errors.Is(err, services.ErrTenantSuspended) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":   "tenant_suspended",
				"message": "La empresa operadora se encuentra suspendida",
			})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error":   "tenant_lookup_failed",
			"message": "No se pudo validar la empresa operadora",
		})
	}

	sender, apiKey, err := h.apiKeyService.CreateSenderWithTenant(
		tenantID,
		req.Name,
		req.Document,
		req.Address,
		req.PhoneNumber,
		req.Email,
		nil,
		"standard",
	)

	if err != nil {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error":   "registration_failed",
			"message": "Could not register sender (check duplicate email)",
		})
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"sender_id": sender.ID,
		"tenant_id": sender.TenantID,
		"name":      sender.Name,
		"document":  sender.Document,
		"email":     sender.Email,
		"api_key":   apiKey,
		"message":   "Sender registered successfully. Save your API key, it won't be shown again.",
	})
}

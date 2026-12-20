package utils

import (
	"encoding/json"
	"log"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
)

func InitFiber() (*fiber.App, error) {
	appFiber := fiber.New(fiber.Config{
		AppName:       "ProTrack API",
		JSONEncoder:   json.Marshal,
		JSONDecoder:   json.Unmarshal,
		CaseSensitive: true,
		StrictRouting: false,
		BodyLimit:     20 * 1024 * 1024, // 20 MB for multipart POD photos + signatures
		ReadTimeout:   30 * time.Second,
		WriteTimeout:  30 * time.Second,
		IdleTimeout:   120 * time.Second,
		ErrorHandler: func(c fiber.Ctx, err error) error {
			code := fiber.StatusInternalServerError
			msg := "Error interno del servidor"
			if e, ok := err.(*fiber.Error); ok {
				code = e.Code
				msg = e.Message
			} else {
				log.Printf("[HTTP ERROR] %s %s: %v", c.Method(), c.Path(), err)
			}
			return c.Status(code).JSON(fiber.Map{
				"error":   "request_error",
				"message": msg,
			})
		},
	})

	appFiber.Use(recover.New(recover.Config{
		EnableStackTrace: true,
	}))

	return appFiber, nil
}

package main

import (
	"context"
	"github.com/joho/godotenv"
	"log"
	"os"
	"os/signal"
	appConfig "protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/database/config"
	"protrack-backend/internal/app/infrastructure/database/migrations"
	"protrack-backend/internal/app/infrastructure/fiber/routers"
	"protrack-backend/internal/app/infrastructure/storage"
	"protrack-backend/internal/utils"
	"syscall"
	"time"
)

func main() {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		log.Fatal("No se pudo leer .env")
	}
	cfg := appConfig.Load()

	db, err := config.SetDB()
	if err != nil {
		log.Fatalf("[STARTUP] Error configurando la base de datos: %v", err)
	}
	defer db.Close()

	// Run idempotent embedded SQL migrations automatically on startup
	if err := migrations.Run(db); err != nil {
		log.Fatalf("[STARTUP] Error ejecutando migraciones SQL: %v", err)
	}

	rootCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	storageSvc := storage.NewStorageService(cfg.Storage)

	messaging, err := utils.InitServicesMessaging(rootCtx, cfg, db, storageSvc.SignURL)
	if err != nil {
		log.Fatalf("[STARTUP] Error iniciando servicios de mensajería/SMTP: %v", err)
	}
	defer messaging.Close()

	app, err := utils.InitFiber()
	if err != nil {
		log.Fatalf("[STARTUP] Error configurando Fiber: %v", err)
	}

	routers.SetupRouters(app, routers.RouterDeps{
		Ctx:               rootCtx,
		DB:                db,
		Cfg:               cfg,
		GenerateReportSvc: messaging.GenerateReportSvc,
		StorageSvc:        storageSvc,
		EmailSender:       messaging.EmailSender,
		QueueProvider:     messaging.QueueProvider,
		QueueHealthy:      messaging.QueueHealthy,
		RabbitHealthy:     messaging.RabbitHealthy,
	})

	// Graceful shutdown on SIGINT / SIGTERM
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		sig := <-sigCh
		log.Printf("[SHUTDOWN] Señal recibida (%v); cerrando servidor ordenadamente...", sig)
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := app.ShutdownWithContext(shutdownCtx); err != nil {
			log.Printf("[SHUTDOWN] Error deteniendo HTTP: %v", err)
		}
	}()

	addr := ":" + cfg.Port
	log.Printf("[STARTUP] ProTrack API escuchando en %s (env=%s)", addr, cfg.AppEnv)
	if err := app.Listen(addr); err != nil {
		log.Printf("[SHUTDOWN] Servidor detenido: %v", err)
	}
}

package config

import (
	"log"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	AppEnv           string
	Port             string
	JWTSecret        string
	AllowedOrigins   []string
	CoordinatorEmail string
	PublicBaseURL    string
	QueueProvider    string
	RabbitMQ         RabbitMQConfig
	SQS              SQSConfig
	SMTP             SMTPConfig
	Storage          StorageConfig
	Maps             MapsConfig
	Omnichannel      OmnichannelConfig
	Payments         PaymentsConfig
}

type RabbitMQConfig struct {
	URL string
}

type SQSConfig struct {
	Region              string
	AccessKey           string
	SecretKey           string
	SessionToken        string
	QueueIncidentsURL   string
	QueueDeliveriesURL  string
	QueueErrorsURL      string
	VisibilityTimeout   int
	WaitTimeSeconds     int
	MaxMessages         int
	ErrorBackoffSeconds int
}

type SMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
}

type StorageConfig struct {
	Provider                    string // "s3" (MinIO/AWS S3) or "local"
	Endpoint                    string // e.g. http://minio:9000
	PublicURL                   string // e.g. https://cdn.protrack.co or /uploads
	Bucket                      string
	AccessKey                   string
	SecretKey                   string
	Region                      string
	LocalDir                    string
	CloudFrontKeyPairID         string
	CloudFrontPrivateKeyBase64  string
	CloudFrontExpirationSeconds int
}

type MapsConfig struct {
	OSRMURL      string
	NominatimURL string
	GoogleAPIKey string
}

type OmnichannelConfig struct {
	FCMServerKey       string
	WhatsAppAPIURL     string
	WhatsAppToken      string
	WhatsAppPhoneID    string
	TwilioAccountSID   string
	TwilioAuthToken    string
	TwilioFromPhone    string
	ProximityThreshold float64 // km to trigger proximity alert
}

type PaymentsConfig struct {
	WompiPublicKey      string
	WompiPrivateKey     string
	WompiIntegrity      string
	WompiWebhookSecret  string
	WompiBaseURL        string
	WompiEnv            string
	StripeSecretKey     string
	StripeWebhookSecret string
	WebhookSecret       string
}

func Load() *Config {
	appEnv := getEnv("APP_ENV", "development")
	coordinatorEmail := getEnv("COORDINATOR_EMAIL", "coord@protrack.co")

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		if strings.EqualFold(appEnv, "production") {
			log.Fatal("JWT_SECRET es obligatorio en producción (APP_ENV=production)")
		}
		log.Println("[WARN] JWT_SECRET no configurado; usando clave efímera de desarrollo")
		jwtSecret = "protrack-dev-only-jwt-secret-min-32-chars!"
	}

	originsRaw := getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:5173,http://localhost:8100,capacitor://localhost,https://localhost")
	var origins []string
	for _, o := range strings.Split(originsRaw, ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			origins = append(origins, o)
		}
	}

	s3AccessKeyRaw := os.Getenv("S3_ACCESS_KEY")
	s3SecretKeyRaw := os.Getenv("S3_SECRET_KEY")

	return &Config{
		AppEnv:           appEnv,
		Port:             getEnv("PORT", "8080"),
		JWTSecret:        jwtSecret,
		AllowedOrigins:   origins,
		CoordinatorEmail: coordinatorEmail,
		PublicBaseURL:    strings.TrimRight(getEnv("PUBLIC_BASE_URL", "http://localhost:8000"), "/"),
		QueueProvider:    strings.ToLower(strings.TrimSpace(getEnv("QUEUE_PROVIDER", "rabbitmq"))),
		RabbitMQ: RabbitMQConfig{
			URL: getEnv("RABBITMQ_URL", "amqp://admin:secret123@localhost:5672/"),
		},
		SQS: SQSConfig{
			Region:              getEnv("SQS_REGION", "us-east-1"),
			AccessKey:           getEnv("SQS_ACCESS_KEY", s3AccessKeyRaw),
			SecretKey:           getEnv("SQS_SECRET_KEY", s3SecretKeyRaw),
			SessionToken:        getEnv("SQS_SESSION_TOKEN", ""),
			QueueIncidentsURL:   getEnv("SQS_QUEUE_INCIDENTS_URL", ""),
			QueueDeliveriesURL:  getEnv("SQS_QUEUE_DELIVERIES_URL", ""),
			QueueErrorsURL:      getEnv("SQS_QUEUE_ERRORS_URL", ""),
			VisibilityTimeout:   getEnvInt("SQS_VISIBILITY_TIMEOUT", 30),
			WaitTimeSeconds:     getEnvInt("SQS_WAIT_TIME_SECONDS", 20),
			MaxMessages:         getEnvInt("SQS_MAX_MESSAGES", 5),
			ErrorBackoffSeconds: getEnvInt("SQS_ERROR_BACKOFF_SECONDS", 3),
		},
		SMTP: SMTPConfig{
			Host:     getEnv("SMTP_HOST", "localhost"),
			Port:     getEnvInt("SMTP_PORT", 1025),
			User:     getEnv("SMTP_USER", ""),
			Password: getEnv("SMTP_PASS", ""),
			From:     getEnv("SMTP_FROM", "notificaciones@protrack.co"),
		},
		Storage: StorageConfig{
			Provider:                    getEnv("STORAGE_PROVIDER", "local"),
			Endpoint:                    strings.TrimRight(getEnv("S3_ENDPOINT", "http://minio:9000"), "/"),
			PublicURL:                   strings.TrimRight(getEnv("STORAGE_PUBLIC_URL", "/uploads"), "/"),
			Bucket:                      getEnv("S3_BUCKET", "protrack-media"),
			AccessKey:                   getEnv("S3_ACCESS_KEY", "protrackadmin"),
			SecretKey:                   getEnv("S3_SECRET_KEY", "protracksecret123"),
			Region:                      getEnv("S3_REGION", "us-east-1"),
			LocalDir:                    getEnv("STORAGE_LOCAL_DIR", "./uploads"),
			CloudFrontKeyPairID:         getEnv("CLOUDFRONT_KEY_PAIR_ID", ""),
			CloudFrontPrivateKeyBase64:  getEnv("CLOUDFRONT_PRIVATE_KEY_BASE64", ""),
			CloudFrontExpirationSeconds: getEnvInt("CLOUDFRONT_URL_EXPIRATION_SECONDS", 300),
		},
		Maps: MapsConfig{
			OSRMURL:      strings.TrimRight(getEnv("OSRM_URL", "https://router.project-osrm.org"), "/"),
			NominatimURL: strings.TrimRight(getEnv("NOMINATIM_URL", "https://nominatim.openstreetmap.org"), "/"),
			GoogleAPIKey: getEnv("GOOGLE_MAPS_API_KEY", ""),
		},
		Omnichannel: OmnichannelConfig{
			FCMServerKey:       getEnv("FCM_SERVER_KEY", ""),
			WhatsAppAPIURL:     strings.TrimRight(getEnv("WHATSAPP_API_URL", "https://graph.facebook.com/v20.0"), "/"),
			WhatsAppToken:      getEnv("WHATSAPP_TOKEN", ""),
			WhatsAppPhoneID:    getEnv("WHATSAPP_PHONE_ID", ""),
			TwilioAccountSID:   getEnv("TWILIO_ACCOUNT_SID", ""),
			TwilioAuthToken:    getEnv("TWILIO_AUTH_TOKEN", ""),
			TwilioFromPhone:    getEnv("TWILIO_FROM_PHONE", ""),
			ProximityThreshold: 1.0,
		},
		Payments: PaymentsConfig{
			WompiPublicKey:      getEnv("WOMPI_PUBLIC_KEY", ""),
			WompiPrivateKey:     getEnv("WOMPI_PRIVATE_KEY", ""),
			WompiIntegrity:      getEnv("WOMPI_INTEGRITY_SECRET", ""),
			WompiWebhookSecret:  getEnv("WOMPI_WEBHOOK_SECRET", getEnv("PAYMENT_WEBHOOK_SECRET", "protrack-webhook-dev")),
			WompiBaseURL:        strings.TrimRight(getEnv("WOMPI_BASE_URL", "https://checkout.wompi.co/p/"), "/"),
			WompiEnv:            getEnv("WOMPI_ENV", "sandbox"),
			StripeSecretKey:     getEnv("STRIPE_SECRET_KEY", ""),
			StripeWebhookSecret: getEnv("STRIPE_WEBHOOK_SECRET", getEnv("PAYMENT_WEBHOOK_SECRET", "protrack-webhook-dev")),
			WebhookSecret:       getEnv("PAYMENT_WEBHOOK_SECRET", "protrack-webhook-dev"),
		},
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		i, err := strconv.Atoi(v)
		if err != nil {
			log.Printf("Valor inválido para %s, usando default %d", key, fallback)
			return fallback
		}
		return i
	}
	return fallback
}

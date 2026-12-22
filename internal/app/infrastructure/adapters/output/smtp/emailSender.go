package smtp

import (
	"bytes"
	"crypto/tls"
	"embed"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/smtp"
	"protrack-backend/internal/app/domain/events"
	"protrack-backend/internal/app/infrastructure/config"
	"strconv"
	"strings"
	"time"
)

type EmailSender struct {
	cfg      *config.SMTPConfig
	template map[string]*template.Template
}

//go:embed templates/*.html
var templateFiles embed.FS

func NewEmailSender(cfg *config.SMTPConfig) (*EmailSender, error) {
	files := map[string]string{
		"incident":    "templates/incident.html",
		"delivery":    "templates/delivery.html",
		"error_alert": "templates/errorAlert.html",
		"coordinator": "templates/coordinator.html",
	}

	parsed := make(map[string]*template.Template, len(files))
	for name, path := range files {
		t, err := template.ParseFS(templateFiles, path)
		if err != nil {
			return nil, fmt.Errorf("cargar template [%s]: %w", name, err)
		}
		parsed[name] = t
	}

	return &EmailSender{cfg: cfg, template: parsed}, nil
}

func (e *EmailSender) SendIncidentReport(evt *events.ReportGeneratedEvent) error {
	html, err := e.render("incident", evt)
	if err != nil {
		return err
	}

	subject := fmt.Sprintf("ProTrack | Reporte de Incidente - Guía %s", evt.NumPackage)
	if err := e.sendMail(evt.SenderEmail, subject, html); err != nil {
		return err
	}

	if evt.CoordinatorEmail != "" && evt.CoordinatorEmail != evt.SenderEmail {
		_ = e.SendCoordinatorCopy(evt)
	}
	return nil
}

func (e *EmailSender) SendDeliveryReport(evt *events.ReportGeneratedEvent) error {
	html, err := e.render("delivery", evt)
	if err != nil {
		return err
	}

	subject := fmt.Sprintf("ProTrack | Comprobante de Entrega (POD) - Guía %s", evt.NumPackage)
	if err := e.sendMail(evt.SenderEmail, subject, html); err != nil {
		return err
	}

	if evt.CoordinatorEmail != "" && evt.CoordinatorEmail != evt.SenderEmail {
		_ = e.SendCoordinatorCopy(evt)
	}
	return nil
}

func (e *EmailSender) SendCoordinatorCopy(evt *events.ReportGeneratedEvent) error {
	if strings.TrimSpace(evt.CoordinatorEmail) == "" {
		return nil
	}
	html, err := e.render("coordinator", evt)
	if err != nil {
		return err
	}

	subject := fmt.Sprintf("ProTrack | Copia Coordinador - Guía %s (%s)", evt.NumPackage, evt.Status)
	return e.sendMail(evt.CoordinatorEmail, subject, html)
}

func (e *EmailSender) SendErrorAlert(evt *events.ReportGeneratedEvent, reason string) error {
	if strings.TrimSpace(evt.CoordinatorEmail) == "" {
		return fmt.Errorf("coordinator email vacío para alerta pkg#%d", evt.PackageID)
	}
	type alertData struct {
		*events.ReportGeneratedEvent
		Reason string
	}

	html, err := e.render("error_alert", alertData{ReportGeneratedEvent: evt, Reason: reason})
	if err != nil {
		return err
	}

	subject := fmt.Sprintf("ProTrack | Alerta de Error en Reporte - Paquete #%d", evt.PackageID)
	return e.sendMail(evt.CoordinatorEmail, subject, html)
}

// SendRawHTML allows omnichannel notifications and driver onboarding emails.
func (e *EmailSender) SendRawHTML(to, subject, htmlBody string) error {
	return e.sendMail(to, subject, htmlBody)
}

func (e *EmailSender) render(name string, data any) (string, error) {
	tmpl, ok := e.template[name]
	if !ok {
		return "", fmt.Errorf("template [%s] no registrado", name)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("ejecutar template [%s]: %w", name, err)
	}
	return buf.String(), nil
}

func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func (e *EmailSender) sendMail(to, subject, htmlBody string) error {
	to = sanitizeHeader(to)
	subject = sanitizeHeader(subject)
	from := sanitizeHeader(e.cfg.From)
	if to == "" {
		return fmt.Errorf("destinatario SMTP vacío")
	}

	msg := fmt.Sprintf(
		"From: %s\r\n"+
			"To: %s\r\n"+
			"Subject: %s\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: text/html; charset=UTF-8\r\n\r\n"+
			"%s",
		from, to, subject, htmlBody,
	)

	addr := net.JoinHostPort(e.cfg.Host, strconv.Itoa(e.cfg.Port))
	conn, err := net.DialTimeout("tcp", addr, 15*time.Second)
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))

	client, err := smtp.NewClient(conn, e.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer client.Close()

	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsCfg := &tls.Config{ServerName: e.cfg.Host}
		_ = client.StartTLS(tlsCfg)
	}

	if e.cfg.User != "" {
		auth := smtp.PlainAuth("", e.cfg.User, e.cfg.Password, e.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(from); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp RCPT TO %s: %w", to, err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	_ = client.Quit()

	log.Printf("[SMTP] Enviado a %s | %s", to, subject)
	return nil
}

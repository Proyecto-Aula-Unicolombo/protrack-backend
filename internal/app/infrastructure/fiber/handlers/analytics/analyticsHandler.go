package analytics

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"fmt"
	"protrack-backend/internal/app/infrastructure/audit"
	"protrack-backend/internal/middleware"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type AnalyticsHandler struct {
	db       *sql.DB
	auditSvc *audit.AuditService
}

func NewAnalyticsHandler(db *sql.DB, auditSvc *audit.AuditService) *AnalyticsHandler {
	return &AnalyticsHandler{db: db, auditSvc: auditSvc}
}

// GetKPIs computes all Business Model KPIs (Sec. 12.1): TAT, OTD, Incidence Rate, POD %, Fleet Utilization, Freight Revenue.
func (h *AnalyticsHandler) GetKPIs(ctx fiber.Ctx) error {
	tenantID, isGlobal := middleware.FilterTenantID(ctx)

	var (
		totalPackages     int64
		deliveredPackages int64
		onTimePackages    int64
		podValidPackages  int64
		avgDeliveryHours  float64
		totalIncidents    int64
		openIncidents     int64
		totalDrivers      int64
		activeDrivers     int64
		busyDrivers       int64
		totalVehicles     int64
		busyVehicles      int64
		totalRevenue      float64
		collectedRevenue  float64
		paidPackages      int64
	)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'entregado'),
			COUNT(*) FILTER (WHERE status = 'entregado' AND (estimated_delivery_at IS NULL OR COALESCE(delivered_at, updated_at) <= estimated_delivery_at)),
			COALESCE(AVG(EXTRACT(EPOCH FROM (COALESCE(delivered_at, updated_at) - created_at)) / 3600.0) FILTER (WHERE status = 'entregado'), 0)
		FROM packages
		WHERE ($1::boolean = true OR tenant_id = $2) AND status <> 'cancelado'
	`, isGlobal, tenantID).Scan(&totalPackages, &deliveredPackages, &onTimePackages, &avgDeliveryHours)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT COUNT(DISTINCT p.id)
		FROM packages p
		JOIN informationdeliveries idv ON idv.idpackage = p.id
		WHERE ($1::boolean = true OR p.tenant_id = $2)
		  AND p.status = 'entregado'
		  AND COALESCE(idv.photo_delivery, '') <> ''
	`, isGlobal, tenantID).Scan(&podValidPackages)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE status <> 'cerrado')
		FROM incidents
		WHERE ($1::boolean = true OR tenant_id = $2)
	`, isGlobal, tenantID).Scan(&totalIncidents, &openIncidents)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE is_active = true),
			COUNT(*) FILTER (WHERE EXISTS (
				SELECT 1 FROM orders o WHERE o.iddriver = drivers.id AND o.status IN ('asignada', 'en camino')
			))
		FROM drivers
		WHERE ($1::boolean = true OR tenant_id = $2)
	`, isGlobal, tenantID).Scan(&totalDrivers, &activeDrivers, &busyDrivers)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE EXISTS (
				SELECT 1 FROM orders o WHERE o.idvehicle = vehicles.id AND o.status IN ('asignada', 'en camino')
			))
		FROM vehicles
		WHERE ($1::boolean = true OR tenant_id = $2) AND COALESCE(is_active, true) = true
	`, isGlobal, tenantID).Scan(&totalVehicles, &busyVehicles)

	_ = h.db.QueryRowContext(ctx.Context(), `
		SELECT
			COALESCE(SUM(c.cost_sending), 0),
			COALESCE(SUM(CASE WHEN c.is_paid THEN c.cost_sending ELSE 0 END), 0),
			COUNT(*) FILTER (WHERE c.is_paid)
		FROM packages p
		JOIN comercialinformations c ON c.id = p.idcomercialinformation
		WHERE ($1::boolean = true OR p.tenant_id = $2) AND p.status <> 'cancelado'
	`, isGlobal, tenantID).Scan(&totalRevenue, &collectedRevenue, &paidPackages)

	// Orders breakdown by status
	ordersByStatus := map[string]int64{}
	if rows, err := h.db.QueryContext(ctx.Context(), `SELECT status, COUNT(*) FROM orders WHERE ($1::boolean = true OR tenant_id = $2) GROUP BY status`, isGlobal, tenantID); err == nil {
		for rows.Next() {
			var st string
			var cnt int64
			if rows.Scan(&st, &cnt) == nil {
				ordersByStatus[st] = cnt
			}
		}
		_ = rows.Close()
	}

	// Packages breakdown by status
	packagesByStatus := map[string]int64{}
	if rows, err := h.db.QueryContext(ctx.Context(), `SELECT status, COUNT(*) FROM packages WHERE ($1::boolean = true OR tenant_id = $2) GROUP BY status`, isGlobal, tenantID); err == nil {
		for rows.Next() {
			var st string
			var cnt int64
			if rows.Scan(&st, &cnt) == nil {
				packagesByStatus[st] = cnt
			}
		}
		_ = rows.Close()
	}

	// Incidents by category
	incidentsByCategory := map[string]int64{}
	if rows, err := h.db.QueryContext(ctx.Context(), `SELECT category, COUNT(*) FROM incidents WHERE ($1::boolean = true OR tenant_id = $2) GROUP BY category`, isGlobal, tenantID); err == nil {
		for rows.Next() {
			var cat string
			var cnt int64
			if rows.Scan(&cat, &cnt) == nil {
				incidentsByCategory[cat] = cnt
			}
		}
		_ = rows.Close()
	}

	// Daily deliveries trend (last 14 days)
	dailyTrend := make([]fiber.Map, 0)
	if rows, err := h.db.QueryContext(ctx.Context(), `
		SELECT TO_CHAR(d::date, 'YYYY-MM-DD') AS day,
		       COUNT(p.id) FILTER (WHERE p.status = 'entregado') AS delivered,
		       COUNT(p.id) AS created
		FROM generate_series(CURRENT_DATE - INTERVAL '13 days', CURRENT_DATE, INTERVAL '1 day') d
		LEFT JOIN packages p ON ($1::boolean = true OR p.tenant_id = $2) AND p.created_at::date = d::date
		GROUP BY d
		ORDER BY d ASC
	`, isGlobal, tenantID); err == nil {
		for rows.Next() {
			var day string
			var deliv, created int64
			if rows.Scan(&day, &deliv, &created) == nil {
				dailyTrend = append(dailyTrend, fiber.Map{
					"date":      day,
					"delivered": deliv,
					"created":   created,
				})
			}
		}
		_ = rows.Close()
	}

	otdPct := 100.0
	if deliveredPackages > 0 {
		otdPct = (float64(onTimePackages) / float64(deliveredPackages)) * 100.0
	}
	podPct := 100.0
	if deliveredPackages > 0 {
		podPct = (float64(podValidPackages) / float64(deliveredPackages)) * 100.0
	}
	incidenceRate := 0.0
	if deliveredPackages > 0 {
		incidenceRate = (float64(totalIncidents) / float64(deliveredPackages)) * 100.0
	} else if totalPackages > 0 {
		incidenceRate = (float64(totalIncidents) / float64(totalPackages)) * 100.0
	}
	driverUtilPct := 0.0
	if activeDrivers > 0 {
		driverUtilPct = (float64(busyDrivers) / float64(activeDrivers)) * 100.0
	}
	vehicleUtilPct := 0.0
	if totalVehicles > 0 {
		vehicleUtilPct = (float64(busyVehicles) / float64(totalVehicles)) * 100.0
	}
	collectionPct := 0.0
	if totalRevenue > 0 {
		collectionPct = (collectedRevenue / totalRevenue) * 100.0
	}

	return ctx.JSON(fiber.Map{
		"data": fiber.Map{
			"tat_avg_hours":             round2(avgDeliveryHours),
			"otd_percentage":            round2(otdPct),
			"incidence_rate_per_100":    round2(incidenceRate),
			"pod_compliance_percentage": round2(podPct),
			"fleet_utilization": fiber.Map{
				"total_drivers":       totalDrivers,
				"active_drivers":      activeDrivers,
				"busy_drivers":        busyDrivers,
				"driver_utilization":  round2(driverUtilPct),
				"total_vehicles":      totalVehicles,
				"busy_vehicles":       busyVehicles,
				"vehicle_utilization": round2(vehicleUtilPct),
			},
			"revenue": fiber.Map{
				"total_cop":           round2(totalRevenue),
				"collected_cop":       round2(collectedRevenue),
				"pending_cop":         round2(totalRevenue - collectedRevenue),
				"collection_rate_pct": round2(collectionPct),
				"paid_packages":       paidPackages,
				"total_packages":      totalPackages,
			},
			"counts": fiber.Map{
				"total_packages":     totalPackages,
				"delivered_packages": deliveredPackages,
				"total_incidents":    totalIncidents,
				"open_incidents":     openIncidents,
			},
			"orders_by_status":      ordersByStatus,
			"packages_by_status":    packagesByStatus,
			"incidents_by_category": incidentsByCategory,
			"daily_trend":           dailyTrend,
			"generated_at":          time.Now().UTC().Format(time.RFC3339),
		},
	})
}

// ExportReport generates managerial reports in Excel-compatible CSV (.csv) or binary PDF (.pdf) (Horizonte 1).
func (h *AnalyticsHandler) ExportReport(ctx fiber.Ctx) error {
	reportType := strings.ToLower(ctx.Query("type", "orders"))
	format := strings.ToLower(ctx.Query("format", "csv"))
	tenantID, isGlobal := middleware.FilterTenantID(ctx)

	var headers []string
	var rowsData [][]string
	var title string

	switch reportType {
	case "incidents":
		title = "ProTrack - Reporte Gerencial de Incidencias"
		headers = []string{"ID", "Orden", "Guia", "Conductor", "Categoria", "Severidad", "Estado", "Descripcion", "Fecha"}
		rows, err := h.db.QueryContext(ctx.Context(), `
			SELECT i.id, i.idorder, COALESCE(p.numpackage, '-'), COALESCE(u.name || ' ' || u.lastname, 'Sin asignar'),
			       i.category, i.severity, i.status, i.description, TO_CHAR(i.created_at, 'YYYY-MM-DD HH24:MI')
			FROM incidents i
			LEFT JOIN packages p ON p.id = i.idpackage
			LEFT JOIN drivers d ON d.id = i.iddriver
			LEFT JOIN users u ON u.id = d.iduser
			WHERE ($1::boolean = true OR i.tenant_id = $2)
			ORDER BY i.created_at DESC
			LIMIT 500
		`, isGlobal, tenantID)
		if err == nil {
			for rows.Next() {
				var id, oid int
				var pkg, drv, cat, sev, st, desc, dt string
				if rows.Scan(&id, &oid, &pkg, &drv, &cat, &sev, &st, &desc, &dt) == nil {
					rowsData = append(rowsData, []string{strconv.Itoa(id), strconv.Itoa(oid), pkg, drv, cat, sev, st, desc, dt})
				}
			}
			_ = rows.Close()
		}
	case "packages":
		title = "ProTrack - Reporte de Paquetes y Recaudo"
		headers = []string{"ID", "Guia", "Estado", "Remitente", "Destino", "Flete COP", "Pagado", "Fragil", "Creado"}
		rows, err := h.db.QueryContext(ctx.Context(), `
			SELECT p.id, p.numpackage, p.status, s.name, a.destination, c.cost_sending, c.is_paid, p.is_fragile, TO_CHAR(p.created_at, 'YYYY-MM-DD HH24:MI')
			FROM packages p
			JOIN senders s ON s.id = p.idsender
			JOIN addresspackages a ON a.id = p.idaddresspackage
			JOIN comercialinformations c ON c.id = p.idcomercialinformation
			WHERE ($1::boolean = true OR p.tenant_id = $2)
			ORDER BY p.created_at DESC
			LIMIT 500
		`, isGlobal, tenantID)
		if err == nil {
			for rows.Next() {
				var id int
				var num, st, snd, dst, dt string
				var cost float64
				var paid, frag bool
				if rows.Scan(&id, &num, &st, &snd, &dst, &cost, &paid, &frag, &dt) == nil {
					rowsData = append(rowsData, []string{
						strconv.Itoa(id), num, st, snd, dst, fmt.Sprintf("%.2f", cost),
						strconv.FormatBool(paid), strconv.FormatBool(frag), dt,
					})
				}
			}
			_ = rows.Close()
		}
	default:
		reportType = "orders"
		title = "ProTrack - Reporte Operativo de Ordenes"
		headers = []string{"Orden", "Estado", "Servicio", "Conductor", "Placa", "Paquetes", "Creada"}
		rows, err := h.db.QueryContext(ctx.Context(), `
			SELECT o.id, o.status, o.typeservice,
			       COALESCE(u.name || ' ' || u.lastname, 'Sin asignar'),
			       COALESCE(v.plate, '-'),
			       (SELECT COUNT(*) FROM packages p WHERE p.idorder = o.id),
			       TO_CHAR(o.create_at, 'YYYY-MM-DD HH24:MI')
			FROM orders o
			LEFT JOIN drivers d ON d.id = o.iddriver
			LEFT JOIN users u ON u.id = d.iduser
			LEFT JOIN vehicles v ON v.id = o.idvehicle
			WHERE ($1::boolean = true OR o.tenant_id = $2)
			ORDER BY o.create_at DESC
			LIMIT 500
		`, isGlobal, tenantID)
		if err == nil {
			for rows.Next() {
				var id, pkgs int
				var st, svc, drv, plate, dt string
				if rows.Scan(&id, &st, &svc, &drv, &plate, &pkgs, &dt) == nil {
					rowsData = append(rowsData, []string{strconv.Itoa(id), st, svc, drv, plate, strconv.Itoa(pkgs), dt})
				}
			}
			_ = rows.Close()
		}
	}

	if format == "pdf" {
		pdfBytes := buildSimplePDF(title, headers, rowsData)
		ctx.Set("Content-Type", "application/pdf")
		ctx.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="protrack_%s_%s.pdf"`, reportType, time.Now().Format("20060102")))
		return ctx.Send(pdfBytes)
	}

	// Excel-compatible UTF-8 BOM CSV
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write(headers)
	for _, r := range rowsData {
		_ = w.Write(r)
	}
	w.Flush()

	ctx.Set("Content-Type", "text/csv; charset=utf-8")
	ctx.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="protrack_%s_%s.csv"`, reportType, time.Now().Format("20060102")))
	return ctx.Send(buf.Bytes())
}

func (h *AnalyticsHandler) ListAuditLogs(ctx fiber.Ctx) error {
	if h.auditSvc == nil {
		return ctx.JSON(fiber.Map{"data": []interface{}{}, "total": 0})
	}
	limit, _ := strconv.Atoi(ctx.Query("limit", "50"))
	offset, _ := strconv.Atoi(ctx.Query("offset", "0"))
	tid, isGlobal := middleware.FilterTenantID(ctx)
	list, total, err := h.auditSvc.List(tid, isGlobal, ctx.Query("entity_type"), ctx.Query("action"), limit, offset)
	if err != nil {
		return ctx.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "audit_list_failed"})
	}
	return ctx.JSON(fiber.Map{"data": list, "total": total})
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100.0
}

// buildSimplePDF creates a valid standalone PDF 1.4 tabular document using Go stdlib only.
func buildSimplePDF(title string, headers []string, rows [][]string) []byte {
	escapePDF := func(s string) string {
		var out strings.Builder
		for _, r := range s {
			if r > 126 {
				switch r {
				case 'á', 'Á':
					r = 'a'
				case 'é', 'É':
					r = 'e'
				case 'í', 'Í':
					r = 'i'
				case 'ó', 'Ó':
					r = 'o'
				case 'ú', 'Ú':
					r = 'u'
				case 'ñ', 'Ñ':
					r = 'n'
				default:
					r = ' '
				}
			}
			switch r {
			case '\\', '(', ')':
				out.WriteByte('\\')
				out.WriteRune(r)
			default:
				out.WriteRune(r)
			}
		}
		return out.String()
	}

	var stream bytes.Buffer
	stream.WriteString("BT\n/F1 14 Tf\n40 760 Td\n")
	stream.WriteString(fmt.Sprintf("(%s) Tj\n", escapePDF(title)))
	stream.WriteString("/F1 9 Tf\n0 -18 Td\n")
	stream.WriteString(fmt.Sprintf("(Generado: %s | Total registros: %d) Tj\n", time.Now().UTC().Format("2006-01-02 15:04 UTC"), len(rows)))
	stream.WriteString("0 -20 Td\n/F1 8 Tf\n")

	headerLine := strings.Join(headers, " | ")
	if len(headerLine) > 105 {
		headerLine = headerLine[:105]
	}
	stream.WriteString(fmt.Sprintf("(%s) Tj\n0 -14 Td\n", escapePDF(headerLine)))

	maxRows := 42
	if len(rows) < maxRows {
		maxRows = len(rows)
	}
	for i := 0; i < maxRows; i++ {
		line := strings.Join(rows[i], " | ")
		if len(line) > 108 {
			line = line[:108] + "..."
		}
		stream.WriteString(fmt.Sprintf("(%s) Tj\n0 -14 Td\n", escapePDF(line)))
	}
	stream.WriteString("ET\n")

	streamBytes := stream.Bytes()

	var pdf bytes.Buffer
	offsets := make([]int, 0, 6)
	writeObj := func(obj string) {
		offsets = append(offsets, pdf.Len())
		pdf.WriteString(obj)
	}

	pdf.WriteString("%PDF-1.4\n")
	writeObj("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	writeObj("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	writeObj("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>\nendobj\n")
	writeObj(fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(streamBytes), string(streamBytes)))
	writeObj("5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")

	xrefStart := pdf.Len()
	pdf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1))
	for _, off := range offsets {
		pdf.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	pdf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefStart))

	return pdf.Bytes()
}

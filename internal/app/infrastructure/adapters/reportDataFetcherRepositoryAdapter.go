package adapters

import (
	"context"
	"database/sql"
	"fmt"
	"protrack-backend/internal/app/domain/events"
	"time"
)

type ReportDataFetcherPostgres struct {
	db               *sql.DB
	coordinatorEmail string
}

func NewReportDataFetcherPostgres(db *sql.DB, coordinatorEmail string) *ReportDataFetcherPostgres {
	return &ReportDataFetcherPostgres{
		db:               db,
		coordinatorEmail: coordinatorEmail,
	}
}

func (r *ReportDataFetcherPostgres) FetchReportData(packageId uint) (*events.ReportGeneratedEvent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	query := `
		SELECT
			p.id,
			p.numpackage,
			p.status,
			ap.origin,
			ap.destination,
			s.id AS sender_id,
			s.name AS sender_name,
			s.email AS sender_email,
			id_info.id AS info_delivery_id,
			id_info.observations,
			id_info.reason_cancellation,
			COALESCE(id_info.photo_delivery, ''),
			id_info.signature_received,
			id_info.evidence_hash,
			id_info.delivered_lat,
			id_info.delivered_lng,
			COALESCE(NULLIF(t.coordinator_email, ''), '') AS tenant_coordinator_email
		FROM packages p
		INNER JOIN addresspackages ap ON ap.id = p.idaddresspackage
		INNER JOIN senders s ON s.id = p.idsender
		LEFT JOIN tenants t ON t.id = p.tenant_id
		LEFT JOIN informationdeliveries id_info ON id_info.idpackage = p.id
		WHERE p.id = $1
		LIMIT 1
	`
	var (
		evt                    events.ReportGeneratedEvent
		infoDeliveryID         sql.NullInt64
		observation            sql.NullString
		reasonCancellation     sql.NullString
		signature              sql.NullString
		evidenceHash           sql.NullString
		deliveredLat           sql.NullFloat64
		deliveredLng           sql.NullFloat64
		tenantCoordinatorEmail string
	)

	err := r.db.QueryRowContext(ctx, query, packageId).Scan(
		&evt.PackageID,
		&evt.NumPackage,
		&evt.Status,
		&evt.Origin,
		&evt.Destination,
		&evt.SenderID,
		&evt.SenderName,
		&evt.SenderEmail,
		&infoDeliveryID,
		&observation,
		&reasonCancellation,
		&evt.PhotoDelivery,
		&signature,
		&evidenceHash,
		&deliveredLat,
		&deliveredLng,
		&tenantCoordinatorEmail,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("paquete #%d no encontrado", packageId)
		}
		return nil, fmt.Errorf("fetch report data pkg#%d: %w", packageId, err)
	}

	if infoDeliveryID.Valid {
		evt.InformationDeliveryID = uint(infoDeliveryID.Int64)
	}
	if observation.Valid {
		evt.Observation = &observation.String
	}
	if reasonCancellation.Valid {
		evt.ReasonCancellation = &reasonCancellation.String
	}
	if signature.Valid && signature.String != "" {
		evt.SignatureReceived = &signature.String
	}
	if evidenceHash.Valid && evidenceHash.String != "" {
		evt.EvidenceHash = &evidenceHash.String
	}
	if deliveredLat.Valid {
		v := deliveredLat.Float64
		evt.DeliveredLat = &v
	}
	if deliveredLng.Valid {
		v := deliveredLng.Float64
		evt.DeliveredLng = &v
	}

	if tenantCoordinatorEmail != "" {
		evt.CoordinatorEmail = tenantCoordinatorEmail
	} else {
		evt.CoordinatorEmail = r.coordinatorEmail
	}
	evt.OccurredAt = time.Now()

	return &evt, nil
}

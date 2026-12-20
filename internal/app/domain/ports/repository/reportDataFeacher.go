package repository

import "protrack-backend/internal/app/domain/events"

type ReportDataFeatcher interface {
	FetchReportData(packageId uint) (*events.ReportGeneratedEvent, error)
}

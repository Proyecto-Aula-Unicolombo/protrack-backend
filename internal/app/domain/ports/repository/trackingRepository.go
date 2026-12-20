package repository

import (
	"context"
	"protrack-backend/internal/app/domain/entities"
)

type TrackingRepository interface {
	RegisterTrack(ctx context.Context, track *entities.Track) error
}

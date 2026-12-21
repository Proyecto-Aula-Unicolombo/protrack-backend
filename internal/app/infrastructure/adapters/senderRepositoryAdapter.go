package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"
)

type SenderRepositoryPostgres struct {
	db *sql.DB
}

func NewSenderRepositoryPostgres(db *sql.DB) *SenderRepositoryPostgres {
	return &SenderRepositoryPostgres{db: db}
}

func (r *SenderRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Sender, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, name, document, address, phonenumber, email
		FROM senders
		WHERE id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`
	var s entities.Sender
	if err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(
		&s.ID, &s.TenantID, &s.Name, &s.Document, &s.Address, &s.PhoneNumber, &s.Email,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("sender get: %w", err)
	}
	return &s, nil
}

func (r *SenderRepositoryPostgres) FindByEmailOrDocument(ctx context.Context, email, document string) (*entities.Sender, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, name, document, address, phonenumber, email
		FROM senders
		WHERE (LOWER(email) = LOWER($1) OR document = $2)
		  AND ($3::boolean = false OR $4::boolean = true OR tenant_id = $5)
		LIMIT 1
	`

	var sender entities.Sender
	if err := r.db.QueryRowContext(ctx, query, email, document, hasScope, isGlobal, tid).Scan(
		&sender.ID, &sender.TenantID, &sender.Name, &sender.Document, &sender.Address, &sender.PhoneNumber, &sender.Email,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("find sender by email or document: %w", err)
	}
	return &sender, nil
}

func (r *SenderRepositoryPostgres) Create(ctx context.Context, tx *sql.Tx, sender *entities.Sender) error {
	tenantID := sender.TenantID
	if tenantID == 0 {
		if scope, ok := tenantctx.FromContext(ctx); ok {
			tid, err := scope.WriteTenantID()
			if err != nil {
				return err
			}
			tenantID = tid
		}
	}
	if tenantID == 0 {
		return tenantctx.ErrMissingTenantContext
	}
	sender.TenantID = tenantID

	query := `
		INSERT INTO senders (tenant_id, name, document, address, phonenumber, email)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`

	args := []interface{}{
		tenantID,
		sender.Name,
		sender.Document,
		sender.Address,
		sender.PhoneNumber,
		sender.Email,
	}

	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, query, args...).Scan(&sender.ID)
	} else {
		err = r.db.QueryRowContext(ctx, query, args...).Scan(&sender.ID)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("sender create canceled: %w", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("sender create timeout: %w", err)
		}
		return fmt.Errorf("sender create: %w", err)
	}
	log.Printf("Sender created successfully with ID: %d (tenant=%d)", sender.ID, tenantID)
	return nil
}

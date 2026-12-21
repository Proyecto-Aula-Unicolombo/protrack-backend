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

type ReceiverRepositoryPostgres struct {
	db *sql.DB
}

func NewReceiverRepositoryPostgres(db *sql.DB) *ReceiverRepositoryPostgres {
	return &ReceiverRepositoryPostgres{db: db}
}

func (r *ReceiverRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Receiver, error) {
	var rc entities.Receiver
	var err error
	if scope, ok := tenantctx.FromContext(ctx); ok {
		tid, isGlobal := scope.EffectiveTenantID()
		err = r.db.QueryRowContext(ctx, `
			SELECT id, tenant_id, name, lastname, phonenumber, email
			FROM receivers
			WHERE id = $1 AND ($2::boolean = true OR tenant_id = $3)
		`, id, isGlobal, tid).Scan(&rc.ID, &rc.TenantID, &rc.Name, &rc.LastName, &rc.PhoneNumber, &rc.Email)
	} else {
		err = r.db.QueryRowContext(ctx, `
			SELECT id, tenant_id, name, lastname, phonenumber, email FROM receivers WHERE id = $1
		`, id).Scan(&rc.ID, &rc.TenantID, &rc.Name, &rc.LastName, &rc.PhoneNumber, &rc.Email)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("receiver get: %w", err)
	}
	return &rc, nil
}

func (r *ReceiverRepositoryPostgres) FindByEmail(ctx context.Context, email string) (*entities.Receiver, error) {
	return r.FindByEmailWithTx(ctx, nil, email)
}

func (r *ReceiverRepositoryPostgres) FindByEmailWithTx(ctx context.Context, tx *sql.Tx, email string) (*entities.Receiver, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, name, lastname, phonenumber, email
		FROM receivers
		WHERE LOWER(email) = LOWER($1)
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
		LIMIT 1
	`

	var receiver entities.Receiver
	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, query, email, hasScope, isGlobal, tid).Scan(
			&receiver.ID, &receiver.TenantID, &receiver.Name, &receiver.LastName, &receiver.PhoneNumber, &receiver.Email,
		)
	} else {
		err = r.db.QueryRowContext(ctx, query, email, hasScope, isGlobal, tid).Scan(
			&receiver.ID, &receiver.TenantID, &receiver.Name, &receiver.LastName, &receiver.PhoneNumber, &receiver.Email,
		)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("find receiver by email: %w", err)
	}
	return &receiver, nil
}

func (r *ReceiverRepositoryPostgres) Create(ctx context.Context, tx *sql.Tx, receiver *entities.Receiver) error {
	tenantID := receiver.TenantID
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
	receiver.TenantID = tenantID

	// Uses composite unique index uq_receivers_tenant_email (tenant_id, LOWER(email))
	query := `
		INSERT INTO receivers (tenant_id, name, lastname, phonenumber, email)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (tenant_id, LOWER(email)) DO UPDATE SET
			name = EXCLUDED.name,
			lastname = EXCLUDED.lastname,
			phonenumber = EXCLUDED.phonenumber
		RETURNING id
	`

	args := []interface{}{
		tenantID,
		receiver.Name,
		receiver.LastName,
		receiver.PhoneNumber,
		receiver.Email,
	}

	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, query, args...).Scan(&receiver.ID)
	} else {
		err = r.db.QueryRowContext(ctx, query, args...).Scan(&receiver.ID)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("receiver create canceled: %w", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("receiver create timeout: %w", err)
		}
		return fmt.Errorf("receiver create: %w", err)
	}
	log.Printf("Receiver created/updated successfully with ID: %d (tenant=%d)", receiver.ID, tenantID)
	return nil
}

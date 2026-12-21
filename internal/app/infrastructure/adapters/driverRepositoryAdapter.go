package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"
)

type DriverRepositoryAdapter struct {
	db *sql.DB
}

func NewDriverRepositoryAdapter(db *sql.DB) *DriverRepositoryAdapter {
	return &DriverRepositoryAdapter{db: db}
}

func (r *DriverRepositoryAdapter) CreateDriverTx(tx *sql.Tx, driver *entities.Driver) error {
	if driver.TenantID == 0 {
		return tenantctx.ErrMissingTenantContext
	}
	query := `INSERT INTO drivers (tenant_id, iduser, phonenumber, license, is_active) VALUES ($1, $2, $3, $4, true)`
	if tx != nil {
		_, err := tx.Exec(query, driver.TenantID, driver.UserID, driver.PhoneNumber, driver.LicenseNo)
		return err
	}
	_, err := r.db.Exec(query, driver.TenantID, driver.UserID, driver.PhoneNumber, driver.LicenseNo)
	return err
}

func (r *DriverRepositoryAdapter) UpdateDriverTx(tx *sql.Tx, driver *entities.Driver) error {
	query := `UPDATE drivers SET phonenumber = $1, license = $2 WHERE iduser = $3`
	if tx != nil {
		_, err := tx.Exec(query, driver.PhoneNumber, driver.LicenseNo, driver.UserID)
		return err
	}
	_, err := r.db.Exec(query, driver.PhoneNumber, driver.LicenseNo, driver.UserID)
	return err
}

func (r *DriverRepositoryAdapter) ListDrivers(limit, offset int, NameOrLastName string) ([]*entities.Driver, error) {
	return r.ListDriversScoped(0, true, limit, offset, NameOrLastName)
}

func (r *DriverRepositoryAdapter) ListDriversScoped(tenantID uint, isGlobal bool, limit, offset int, NameOrLastName string) ([]*entities.Driver, error) {
	query := `
		SELECT
			d.id,
			d.tenant_id,
			u.name,
			u.lastname,
			d.phonenumber,
			d.license,
			d.is_active,
			latest_order.order_id
		FROM drivers d
		JOIN users u ON d.iduser = u.id
		LEFT JOIN LATERAL (
			SELECT o.id AS order_id
			FROM orders o
			WHERE o.iddriver = d.id AND o.tenant_id = d.tenant_id
			ORDER BY o.create_at DESC
			LIMIT 1
		) AS latest_order ON true
		WHERE 1=1
	`

	args := []interface{}{}
	argsPosition := 1

	if !isGlobal {
		query += fmt.Sprintf(" AND d.tenant_id = $%d", argsPosition)
		args = append(args, tenantID)
		argsPosition++
	}
	if NameOrLastName != "" {
		query += fmt.Sprintf(" AND (u.name ILIKE $%d OR u.lastname ILIKE $%d)", argsPosition, argsPosition)
		args = append(args, fmt.Sprintf("%%%s%%", NameOrLastName))
		argsPosition++
	}
	query += fmt.Sprintf(" ORDER BY d.id LIMIT $%d OFFSET $%d", argsPosition, argsPosition+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("error listing drivers: %w", err)
	}
	defer rows.Close()

	var drivers []*entities.Driver
	var orderID sql.NullInt64
	for rows.Next() {
		driver := entities.Driver{User: &entities.User{}}
		if err := rows.Scan(&driver.ID, &driver.TenantID, &driver.User.Name, &driver.User.LastName, &driver.PhoneNumber, &driver.LicenseNo, &driver.IsActive, &orderID); err != nil {
			return nil, fmt.Errorf("error scanning driver row: %w", err)
		}
		if orderID.Valid {
			driver.NumOrder = uint(orderID.Int64)
		}
		drivers = append(drivers, &driver)
	}
	return drivers, rows.Err()
}

func (r *DriverRepositoryAdapter) GetDriverByUserID(userID uint) (*entities.Driver, error) {
	query := `SELECT id, tenant_id, iduser, phonenumber, license, is_active FROM drivers WHERE iduser = $1`
	driver := &entities.Driver{}
	err := r.db.QueryRow(query, userID).Scan(&driver.ID, &driver.TenantID, &driver.UserID, &driver.PhoneNumber, &driver.LicenseNo, &driver.IsActive)
	if err != nil {
		return nil, err
	}
	return driver, nil
}

func (r *DriverRepositoryAdapter) DeleteDriverByUserIDTx(tx *sql.Tx, userID uint) error {
	query := `DELETE FROM drivers WHERE iduser = $1`
	if tx != nil {
		_, err := tx.Exec(query, userID)
		return err
	}
	_, err := r.db.Exec(query, userID)
	return err
}

func (r *DriverRepositoryAdapter) GetByID(ctx context.Context, id uint) (*entities.Driver, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT
			d.id,
			d.tenant_id,
			u.name,
			u.lastname,
			u.email,
			d.phonenumber,
			d.license,
			d.is_active,
			o.id AS order_id,
			o.status AS order_status
		FROM drivers d
		JOIN users u ON d.iduser = u.id
		LEFT JOIN orders o ON d.id = o.iddriver AND o.tenant_id = d.tenant_id
		WHERE d.id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR d.tenant_id = $4)
		ORDER BY o.create_at DESC
		LIMIT 1
	`
	driver := entities.Driver{User: &entities.User{}}
	var orderID sql.NullInt64
	var orderStatus sql.NullString
	err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(
		&driver.ID,
		&driver.TenantID,
		&driver.User.Name,
		&driver.User.LastName,
		&driver.User.Email,
		&driver.PhoneNumber,
		&driver.LicenseNo,
		&driver.IsActive,
		&orderID,
		&orderStatus,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("driver not found with id %d", id)
		}
		return nil, fmt.Errorf("get driver by id: %w", err)
	}
	if orderID.Valid {
		driver.NumOrder = uint(orderID.Int64)
	}
	if orderStatus.Valid {
		driver.OrderStatus = orderStatus.String
	}
	return &driver, nil
}

func (r *DriverRepositoryAdapter) CountDrivers(nameLastName string) (int64, error) {
	return r.CountDriversScoped(0, true, nameLastName)
}

func (r *DriverRepositoryAdapter) CountDriversScoped(tenantID uint, isGlobal bool, nameLastName string) (int64, error) {
	query := `
		SELECT COUNT(*) FROM drivers d
		JOIN users u ON d.iduser = u.id
		WHERE ($1::boolean = true OR d.tenant_id = $2)
		  AND ($3 = '' OR u.name ILIKE '%' || $3 || '%' OR u.lastname ILIKE '%' || $3 || '%')
	`
	var count int64
	if err := r.db.QueryRow(query, isGlobal, tenantID, nameLastName).Scan(&count); err != nil {
		return 0, fmt.Errorf("count drivers: %w", err)
	}
	return count, nil
}

func (r *DriverRepositoryAdapter) UpdateDriverStatus(driverID uint, isActive bool) error {
	query := `UPDATE drivers SET is_active = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`
	_, err := r.db.Exec(query, isActive, driverID)
	if err != nil {
		return fmt.Errorf("update driver status: %w", err)
	}
	return nil
}

func (r *DriverRepositoryAdapter) ListDriversUnassigned() ([]*entities.Driver, error) {
	return r.ListDriversUnassignedScoped(0, true)
}

func (r *DriverRepositoryAdapter) ListDriversUnassignedScoped(tenantID uint, isGlobal bool) ([]*entities.Driver, error) {
	query := `
		SELECT d.id, d.tenant_id, u.name, u.lastname, d.license
		FROM drivers d
		JOIN users u ON d.iduser = u.id
		WHERE d.is_active = true
		  AND ($1::boolean = true OR d.tenant_id = $2)
		  AND NOT EXISTS (
			SELECT 1 FROM orders o
			WHERE o.iddriver = d.id
			  AND o.status IN ('asignada', 'en camino')
		  )
		ORDER BY d.id ASC
	`
	rows, err := r.db.Query(query, isGlobal, tenantID)
	if err != nil {
		return nil, fmt.Errorf("error to get drivers: %w", err)
	}
	defer rows.Close()

	var drivers []*entities.Driver
	for rows.Next() {
		driver := entities.Driver{User: &entities.User{}}
		if err := rows.Scan(&driver.ID, &driver.TenantID, &driver.User.Name, &driver.User.LastName, &driver.LicenseNo); err != nil {
			return nil, fmt.Errorf("error scanning driver row: %w", err)
		}
		drivers = append(drivers, &driver)
	}
	return drivers, rows.Err()
}

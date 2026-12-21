package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"

	"github.com/lib/pq"
)

var (
	ErrVehicleNotFound      = errors.New("vehicle not found")
	ErrVehicleAlreadyExists = errors.New("vehicle already exists")
)

type VehicleRepositoryPostgres struct {
	db *sql.DB
}

func NewVehicleRepositoryPostgres(db *sql.DB) *VehicleRepositoryPostgres {
	return &VehicleRepositoryPostgres{db: db}
}

func (r *VehicleRepositoryPostgres) CreateVehicleTx(v *entities.Vehicle) error {
	if v.TenantID == 0 {
		return tenantctx.ErrMissingTenantContext
	}
	query := `
		INSERT INTO vehicles (tenant_id, plate, brand, model, color, vehicletype)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`

	err := r.db.QueryRow(query,
		v.TenantID,
		v.Plate,
		v.Brand,
		v.Model,
		v.Color,
		v.VehicleType,
	).Scan(&v.ID)
	if err != nil {
		if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23505" {
			return ErrVehicleAlreadyExists
		}
		return fmt.Errorf("error creating vehicle: %w", err)
	}
	return nil
}

func (r *VehicleRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Vehicle, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	var v entities.Vehicle
	query := `
		SELECT id, tenant_id, plate, brand, model, color, vehicletype
		FROM vehicles
		WHERE id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`

	err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(
		&v.ID, &v.TenantID, &v.Plate, &v.Brand, &v.Model, &v.Color, &v.VehicleType,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrVehicleNotFound
		}
		return nil, fmt.Errorf("get vehicle by id: %w", err)
	}
	return &v, nil
}

func (r *VehicleRepositoryPostgres) HasActiveVehicleInOrder(ctx context.Context, id uint) (bool, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT EXISTS(
			SELECT 1 FROM orders
			WHERE idvehicle = $1
			  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
			  AND status IN ('pendiente', 'asignada', 'en camino', 'incidente')
		)
	`

	var exists bool
	err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(&exists)
	return exists, err
}

func (r *VehicleRepositoryPostgres) DeleteVehicle(id uint) error {
	query := `DELETE FROM vehicles WHERE id = $1`
	res, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("error deleting vehicle: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("error checking rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrVehicleNotFound
	}
	return nil
}

func (r *VehicleRepositoryPostgres) ListVehicles(limit int, offset int, PlateBrandOrModel, vehicleType string) ([]*entities.Vehicle, error) {
	return r.ListVehiclesScoped(0, true, limit, offset, PlateBrandOrModel, vehicleType)
}

func (r *VehicleRepositoryPostgres) ListVehiclesScoped(tenantID uint, isGlobal bool, limit int, offset int, PlateBrandOrModel, vehicleType string) ([]*entities.Vehicle, error) {
	query := `
		SELECT DISTINCT ON (v.id)
			v.id,
			v.tenant_id,
			v.plate,
			v.brand,
			v.model,
			v.color,
			v.vehicletype,
			u.name AS driver_name,
			u.lastname AS driver_last_name
		FROM vehicles v
		LEFT JOIN orders o ON v.id = o.idvehicle AND o.tenant_id = v.tenant_id
		LEFT JOIN drivers d ON o.iddriver = d.id
		LEFT JOIN users u ON d.iduser = u.id
		WHERE 1=1
	`
	args := []interface{}{}
	argPosition := 1

	if !isGlobal {
		query += fmt.Sprintf(" AND v.tenant_id = $%d", argPosition)
		args = append(args, tenantID)
		argPosition++
	}
	if PlateBrandOrModel != "" {
		query += fmt.Sprintf(" AND (v.plate ILIKE $%d OR v.brand ILIKE $%d OR v.model ILIKE $%d)", argPosition, argPosition, argPosition)
		args = append(args, "%"+PlateBrandOrModel+"%")
		argPosition++
	}
	if vehicleType != "" {
		query += fmt.Sprintf(" AND v.vehicletype = $%d", argPosition)
		args = append(args, vehicleType)
		argPosition++
	}

	query += " ORDER BY v.id, o.id DESC LIMIT $" + fmt.Sprint(argPosition) + " OFFSET $" + fmt.Sprint(argPosition+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("error listing vehicles: %w", err)
	}
	defer rows.Close()

	var vehicles []*entities.Vehicle
	var driverName, driverLastName sql.NullString
	for rows.Next() {
		var vehicle entities.Vehicle
		if err := rows.Scan(&vehicle.ID, &vehicle.TenantID, &vehicle.Plate, &vehicle.Brand, &vehicle.Model, &vehicle.Color, &vehicle.VehicleType, &driverName, &driverLastName); err != nil {
			return nil, fmt.Errorf("error scanning vehicle row: %w", err)
		}
		if driverName.Valid {
			vehicle.AssignedDriverName = driverName.String
		}
		if driverLastName.Valid {
			vehicle.AssignedDriverLastName = driverLastName.String
		}
		vehicles = append(vehicles, &vehicle)
	}
	return vehicles, rows.Err()
}

func (r *VehicleRepositoryPostgres) CountVehicles(PlateBrandOrModel, vehicleType string) (int64, error) {
	return r.CountVehiclesScoped(0, true, PlateBrandOrModel, vehicleType)
}

func (r *VehicleRepositoryPostgres) CountVehiclesScoped(tenantID uint, isGlobal bool, PlateBrandOrModel, vehicleType string) (int64, error) {
	query := `SELECT COUNT(*) FROM vehicles WHERE 1=1`
	args := []interface{}{}
	argPosition := 1

	if !isGlobal {
		query += fmt.Sprintf(" AND tenant_id = $%d", argPosition)
		args = append(args, tenantID)
		argPosition++
	}
	if PlateBrandOrModel != "" {
		query += fmt.Sprintf(" AND (plate ILIKE $%d OR brand ILIKE $%d OR model ILIKE $%d)", argPosition, argPosition, argPosition)
		args = append(args, "%"+PlateBrandOrModel+"%")
		argPosition++
	}
	if vehicleType != "" {
		query += fmt.Sprintf(" AND vehicletype = $%d", argPosition)
		args = append(args, vehicleType)
		argPosition++
	}

	var count int64
	if err := r.db.QueryRow(query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("error counting vehicles: %w", err)
	}
	return count, nil
}

func (r *VehicleRepositoryPostgres) UpdateVehicle(vehicle *entities.Vehicle) error {
	query := `
		UPDATE vehicles
		SET plate = $1, brand = $2, model = $3, color = $4, vehicletype = $5, updated_at = CURRENT_TIMESTAMP
		WHERE id = $6
	`
	res, err := r.db.Exec(query, vehicle.Plate, vehicle.Brand, vehicle.Model, vehicle.Color, vehicle.VehicleType, vehicle.ID)
	if err != nil {
		return fmt.Errorf("error updating vehicle: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("error checking rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrVehicleNotFound
	}
	return nil
}

func (r *VehicleRepositoryPostgres) ListVehiclesUnassigned() ([]*entities.Vehicle, error) {
	return r.ListVehiclesUnassignedScoped(0, true)
}

func (r *VehicleRepositoryPostgres) ListVehiclesUnassignedScoped(tenantID uint, isGlobal bool) ([]*entities.Vehicle, error) {
	query := `
		SELECT v.id, v.tenant_id, v.plate, v.brand, v.model, v.vehicletype
		FROM vehicles v
		WHERE COALESCE(v.is_active, true) = true
		  AND ($1::boolean = true OR v.tenant_id = $2)
		  AND NOT EXISTS (
			SELECT 1 FROM orders o
			WHERE o.idvehicle = v.id
			  AND o.status IN ('asignada', 'en camino')
		  )
		ORDER BY v.id ASC
	`
	rows, err := r.db.Query(query, isGlobal, tenantID)
	if err != nil {
		return nil, fmt.Errorf("error listing unassigned vehicles: %w", err)
	}
	defer rows.Close()

	var vehicles []*entities.Vehicle
	for rows.Next() {
		var vehicle entities.Vehicle
		if err := rows.Scan(&vehicle.ID, &vehicle.TenantID, &vehicle.Plate, &vehicle.Brand, &vehicle.Model, &vehicle.VehicleType); err != nil {
			return nil, fmt.Errorf("error scanning vehicle row: %w", err)
		}
		vehicles = append(vehicles, &vehicle)
	}
	return vehicles, rows.Err()
}

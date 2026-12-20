package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"

	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"

	"github.com/lib/pq"
)

type PackageRepositoryPostgres struct {
	db *sql.DB
}

func NewPackageRepositoryPostgres(db *sql.DB) *PackageRepositoryPostgres {
	return &PackageRepositoryPostgres{db: db}
}

func (r *PackageRepositoryPostgres) Create(ctx context.Context, tx *sql.Tx, pkg *entities.Package) error {
	query := `
		INSERT INTO packages (
			numpackage,
			status,
			descriptioncontent,
			weight,
			dimension,
			declared_value,
			type_package,
			is_fragile,
			idaddresspackage,
			idcomercialinformation,
			idsender,
			idreceivers
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id
	`

	args := []interface{}{
		pkg.NumPackage,
		pkg.Status,
		pkg.DescriptionContent,
		pkg.Weight,
		pkg.Dimension,
		pkg.DeclaredValue,
		pkg.TypePackage,
		pkg.IsFragile,
		pkg.AddressPackageID,
		pkg.ComercialInformationID,
		pkg.SenderID,
		pkg.ReceiverID,
	}

	var rowErr error
	if tx != nil {
		rowErr = tx.QueryRowContext(ctx, query, args...).Scan(&pkg.ID)
	} else {
		rowErr = r.db.QueryRowContext(ctx, query, args...).Scan(&pkg.ID)
	}

	if rowErr == nil {
		log.Printf("✓ Package created successfully: ID=%d, NumPackage=%s", pkg.ID, pkg.NumPackage)
		return nil
	}

	if isDuplicatePackageError(rowErr) {

		existingPkg, err := r.GetByNumPackage(ctx, pkg.NumPackage)
		if err != nil && existingPkg == nil {
			return &PackageConflictError{
				NumPackage: pkg.NumPackage,
				ExistingID: 0,
			}
		}
		return &PackageConflictError{
			NumPackage: pkg.NumPackage,
			ExistingID: existingPkg.ID,
		}
	}

	return fmt.Errorf("package create: %w", rowErr)
}

func (r *PackageRepositoryPostgres) GetByNumPackage(ctx context.Context, numPackage string) (*entities.Package, error) {
	query := `
		SELECT id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile,
		idorder, idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at, updated_at
		FROM packages
		WHERE numpackage = $1
	`

	var pkg entities.Package
	var scanErr error

	scanErr = r.db.QueryRowContext(ctx, query, numPackage).Scan(
		&pkg.ID,
		&pkg.NumPackage,
		&pkg.Status,
		&pkg.DescriptionContent,
		&pkg.Weight,
		&pkg.Dimension,
		&pkg.DeclaredValue,
		&pkg.TypePackage,
		&pkg.IsFragile,
		&pkg.OrderID,
		&pkg.AddressPackageID,
		&pkg.ComercialInformationID,
		&pkg.SenderID,
		&pkg.ReceiverID,
		&pkg.CreatedAt,
		&pkg.UpdatedAt,
	)

	if scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, repository.ErrPackageNotFound
		}
		return nil, fmt.Errorf("get package by numpackage: %w", scanErr)
	}
	return &pkg, nil
}

func (r *PackageRepositoryPostgres) GetStatusPackageToCancel(ctx context.Context, id uint) (*entities.Package, error) {
	query := `
		SELECT status
		FROM packages
		WHERE id = $1
	`

	var pkg entities.Package
	var scanErr error
	scanErr = r.db.QueryRowContext(ctx, query, id).Scan(
		&pkg.Status,
	)
	if scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, repository.ErrPackageNotFound
		}
		return nil, fmt.Errorf("get package status to cancel: %w", scanErr)
	}
	return &pkg, nil
}

func (r *PackageRepositoryPostgres) DeletePackage(ctx context.Context, tx *sql.Tx, id uint) error {
	query := `DELETE FROM packages WHERE id = $1`

	var err error
	if tx != nil {
		_, err = tx.ExecContext(ctx, query, id)
	} else {
		_, err = r.db.ExecContext(ctx, query, id)
	}
	return err
}

func (r *PackageRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Package, error) {
	query := `
		SELECT id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile, idorder,
		       idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at, updated_at
		FROM packages
		WHERE id = $1
	`
	var pkg entities.Package
	var scanErr error
	scanErr = r.db.QueryRowContext(ctx, query, id).Scan(
		&pkg.ID,
		&pkg.NumPackage,
		&pkg.Status,
		&pkg.DescriptionContent,
		&pkg.Weight,
		&pkg.Dimension,
		&pkg.DeclaredValue,
		&pkg.TypePackage,
		&pkg.IsFragile,
		&pkg.OrderID,
		&pkg.AddressPackageID,
		&pkg.ComercialInformationID,
		&pkg.SenderID,
		&pkg.ReceiverID,
		&pkg.CreatedAt,
		&pkg.UpdatedAt,
	)

	if scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, repository.ErrPackageNotFound
		}
		return nil, fmt.Errorf("get package by id: %w", scanErr)
	}

	return &pkg, nil
}

func (r *PackageRepositoryPostgres) ListPackagesBySenderID(ctx context.Context, senderID uint, limit, offset int) ([]*entities.Package, error) {
	query := `
		SELECT id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile,
		       idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at
		FROM packages
		WHERE idsender = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`
	rows, err := r.db.QueryContext(ctx, query, senderID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.NumPackage,
			&pkg.Status,
			&pkg.DescriptionContent,
			&pkg.Weight,
			&pkg.Dimension,
			&pkg.DeclaredValue,
			&pkg.TypePackage,
			&pkg.IsFragile,
			&pkg.AddressPackageID,
			&pkg.ComercialInformationID,
			&pkg.SenderID,
			&pkg.ReceiverID,
			&pkg.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("list packages: %w", err)
		}
		packages = append(packages, &pkg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	return packages, nil
}

func (r *PackageRepositoryPostgres) ListPackages(ctx context.Context, limit, offset int) ([]*entities.Package, error) {
	query := `
		 SELECT 
			id, 
			numpackage, 
			status, 
			descriptioncontent, 
			weight, 
			dimension, 
			declared_value, 
			type_package, 
			is_fragile,
			idaddresspackage, 
			idcomercialinformation, 
			idsender, 
			idreceivers, 
			created_at
		FROM packages 
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`
	rows, err := r.db.QueryContext(ctx, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.NumPackage,
			&pkg.Status,
			&pkg.DescriptionContent,
			&pkg.Weight,
			&pkg.Dimension,
			&pkg.DeclaredValue,
			&pkg.TypePackage,
			&pkg.IsFragile,
			&pkg.AddressPackageID,
			&pkg.ComercialInformationID,
			&pkg.SenderID,
			&pkg.ReceiverID,
			&pkg.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("list packages: %w", err)
		}
		packages = append(packages, &pkg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	return packages, nil
}

func (r *PackageRepositoryPostgres) ListPackagestoCreateOrder(ctx context.Context, limit, offset int) ([]*entities.Package, error) {
	query := `
		 SELECT 
			p.id, 
			p.numpackage, 
			p.status,  
			p.type_package, 
			p.idaddresspackage,
			p.idreceivers 
		FROM packages p
		LEFT JOIN informationdeliveries ind ON p.id = ind.idpackage
		WHERE ind.idpackage IS NULL 
		AND p.status NOT IN ('entregado', 'incidente', 'asignado', 'en camino')
		ORDER BY p.created_at DESC
		LIMIT $1 OFFSET $2
	`
	rows, err := r.db.QueryContext(ctx, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.NumPackage,
			&pkg.Status,
			&pkg.TypePackage,
			&pkg.AddressPackageID,
			&pkg.ReceiverID,
		); err != nil {
			return nil, fmt.Errorf("list packages: %w", err)
		}
		packages = append(packages, &pkg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	return packages, nil
}

type PackageConflictError struct {
	NumPackage string
	ExistingID uint
}

func (e *PackageConflictError) Error() string {
	if e.ExistingID == 0 {
		return fmt.Sprintf("package with numpackage %s already exists (ID unknown)", e.NumPackage)
	}
	return fmt.Sprintf("package with numpackage %s already exists with id %d", e.NumPackage, e.ExistingID)
}

func isDuplicatePackageError(err error) bool {
	if err == nil {
		return false
	}

	// PostgreSQL unique violation error code: 23505
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		isDuplicate := pqErr.Code == "23505"
		return isDuplicate && (pqErr.Constraint == "packages_numpackage_key" ||
			strings.Contains(pqErr.Message, "packages_numpackage_key"))
	}

	// Fallback: buscar en el mensaje de error
	errMsg := err.Error()
	isDuplicate := strings.Contains(errMsg, "duplicate key") &&
		strings.Contains(errMsg, "packages_numpackage_key")

	return isDuplicate
}

func (r *PackageRepositoryPostgres) UnassignPackagesFromOrder(ctx context.Context, tx *sql.Tx, orderID uint) error {
	query := `UPDATE packages SET idorder = NULL, status = 'pendiente', updated_at = CURRENT_TIMESTAMP WHERE idorder = $1 AND status IN ('asignado', 'pendiente')`

	var err error
	if tx != nil {
		_, err = tx.ExecContext(ctx, query, orderID)
	} else {
		_, err = r.db.ExecContext(ctx, query, orderID)
	}

	if err != nil {
		return fmt.Errorf("unassign packages from order: %w", err)
	}

	return nil
}

func (r *PackageRepositoryPostgres) UpdatePackageStatusDelivery(ctx context.Context, tx *sql.Tx, newStatus string, packageID uint) error {
	query := `
		UPDATE packages 
		SET status = $1
		WHERE id = $2 
		`
	if tx != nil {
		_, err := tx.ExecContext(ctx, query, newStatus, packageID)
		if err != nil {
			return fmt.Errorf("update package status delivery: %w", err)
		}
	}

	return nil
}

func (r *PackageRepositoryPostgres) CountPackagesToCreateOrder(ctx context.Context) (int64, error) {
	query := `SELECT COUNT(*) FROM packages WHERE status = 'pendiente' AND idorder IS NULL`
	var count int64
	if err := r.db.QueryRowContext(ctx, query).Scan(&count); err != nil {
		return 0, fmt.Errorf("count packages: %w", err)
	}
	return count, nil
}

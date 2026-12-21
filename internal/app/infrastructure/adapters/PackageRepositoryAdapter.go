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
	"protrack-backend/internal/app/domain/tenantctx"

	"github.com/lib/pq"
)

type PackageRepositoryPostgres struct {
	db *sql.DB
}

func NewPackageRepositoryPostgres(db *sql.DB) *PackageRepositoryPostgres {
	return &PackageRepositoryPostgres{db: db}
}

func (r *PackageRepositoryPostgres) Create(ctx context.Context, tx *sql.Tx, pkg *entities.Package) error {
	tenantID := pkg.TenantID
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
	pkg.TenantID = tenantID

	query := `
		INSERT INTO packages (
			tenant_id,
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
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id
	`

	args := []interface{}{
		tenantID,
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
		log.Printf("✓ Package created successfully: ID=%d, TenantID=%d, NumPackage=%s", pkg.ID, tenantID, pkg.NumPackage)
		return nil
	}

	if isDuplicatePackageError(rowErr) {
		existingPkg, err := r.GetByNumPackage(ctx, pkg.NumPackage)
		if err != nil || existingPkg == nil {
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
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile,
		       idorder, idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at, updated_at
		FROM packages
		WHERE numpackage = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`

	var pkg entities.Package
	scanErr := r.db.QueryRowContext(ctx, query, numPackage, hasScope, isGlobal, tid).Scan(
		&pkg.ID,
		&pkg.TenantID,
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
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT status, tenant_id
		FROM packages
		WHERE id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`

	var pkg entities.Package
	if err := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(&pkg.Status, &pkg.TenantID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, repository.ErrPackageNotFound
		}
		return nil, fmt.Errorf("get package status to cancel: %w", err)
	}
	return &pkg, nil
}

func (r *PackageRepositoryPostgres) DeletePackage(ctx context.Context, tx *sql.Tx, id uint) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `DELETE FROM packages WHERE id = $1 AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)`

	var err error
	if tx != nil {
		_, err = tx.ExecContext(ctx, query, id, hasScope, isGlobal, tid)
	} else {
		_, err = r.db.ExecContext(ctx, query, id, hasScope, isGlobal, tid)
	}
	return err
}

func (r *PackageRepositoryPostgres) GetByID(ctx context.Context, id uint) (*entities.Package, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile, idorder,
		       idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at, updated_at
		FROM packages
		WHERE id = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`
	var pkg entities.Package
	scanErr := r.db.QueryRowContext(ctx, query, id, hasScope, isGlobal, tid).Scan(
		&pkg.ID,
		&pkg.TenantID,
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
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT id, tenant_id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile,
		       idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at
		FROM packages
		WHERE idsender = $1
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
		ORDER BY created_at DESC
		LIMIT $5 OFFSET $6
	`
	rows, err := r.db.QueryContext(ctx, query, senderID, hasScope, isGlobal, tid, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.TenantID,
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
	return packages, rows.Err()
}

func (r *PackageRepositoryPostgres) ListPackages(ctx context.Context, limit, offset int) ([]*entities.Package, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT
			id, tenant_id, numpackage, status, descriptioncontent, weight, dimension, declared_value,
			type_package, is_fragile, idaddresspackage, idcomercialinformation, idsender, idreceivers, created_at
		FROM packages
		WHERE ($1::boolean = false OR $2::boolean = true OR tenant_id = $3)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := r.db.QueryContext(ctx, query, hasScope, isGlobal, tid, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.TenantID,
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
	return packages, rows.Err()
}

func (r *PackageRepositoryPostgres) ListPackagestoCreateOrder(ctx context.Context, limit, offset int) ([]*entities.Package, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT
			p.id, p.tenant_id, p.numpackage, p.status, p.type_package, p.idaddresspackage, p.idreceivers
		FROM packages p
		LEFT JOIN informationdeliveries ind ON p.id = ind.idpackage
		WHERE ind.idpackage IS NULL
		  AND p.status NOT IN ('entregado', 'incidente', 'asignado', 'en camino')
		  AND ($1::boolean = false OR $2::boolean = true OR p.tenant_id = $3)
		ORDER BY p.created_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := r.db.QueryContext(ctx, query, hasScope, isGlobal, tid, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	var packages []*entities.Package
	for rows.Next() {
		var pkg entities.Package
		if err := rows.Scan(
			&pkg.ID,
			&pkg.TenantID,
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
	return packages, rows.Err()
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

	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		isDuplicate := pqErr.Code == "23505"
		return isDuplicate && (pqErr.Constraint == "packages_numpackage_key" ||
			strings.Contains(pqErr.Message, "packages_numpackage_key"))
	}

	errMsg := err.Error()
	return strings.Contains(errMsg, "duplicate key") &&
		strings.Contains(errMsg, "packages_numpackage_key")
}

func (r *PackageRepositoryPostgres) UnassignPackagesFromOrder(ctx context.Context, tx *sql.Tx, orderID uint) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		UPDATE packages
		SET idorder = NULL, status = 'pendiente', updated_at = CURRENT_TIMESTAMP
		WHERE idorder = $1 AND status IN ('asignado', 'pendiente')
		  AND ($2::boolean = false OR $3::boolean = true OR tenant_id = $4)
	`

	var err error
	if tx != nil {
		_, err = tx.ExecContext(ctx, query, orderID, hasScope, isGlobal, tid)
	} else {
		_, err = r.db.ExecContext(ctx, query, orderID, hasScope, isGlobal, tid)
	}
	if err != nil {
		return fmt.Errorf("unassign packages from order: %w", err)
	}
	return nil
}

func (r *PackageRepositoryPostgres) UpdatePackageStatusDelivery(ctx context.Context, tx *sql.Tx, newStatus string, packageID uint) error {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		UPDATE packages
		SET status = $1
		WHERE id = $2
		  AND ($3::boolean = false OR $4::boolean = true OR tenant_id = $5)
	`
	if tx != nil {
		if _, err := tx.ExecContext(ctx, query, newStatus, packageID, hasScope, isGlobal, tid); err != nil {
			return fmt.Errorf("update package status delivery: %w", err)
		}
	}
	return nil
}

func (r *PackageRepositoryPostgres) CountPackagesToCreateOrder(ctx context.Context) (int64, error) {
	scope, hasScope := tenantctx.FromContext(ctx)
	tid, isGlobal := uint(0), false
	if hasScope {
		tid, isGlobal = scope.EffectiveTenantID()
	}

	query := `
		SELECT COUNT(*) FROM packages
		WHERE status = 'pendiente' AND idorder IS NULL
		  AND ($1::boolean = false OR $2::boolean = true OR tenant_id = $3)
	`
	var count int64
	if err := r.db.QueryRowContext(ctx, query, hasScope, isGlobal, tid).Scan(&count); err != nil {
		return 0, fmt.Errorf("count packages: %w", err)
	}
	return count, nil
}

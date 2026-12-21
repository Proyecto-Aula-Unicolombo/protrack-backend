package adapters

import (
	"database/sql"
	"errors"
	"fmt"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/tenantctx"
)

var (
	ErrUserNotFound = errors.New("user not found")
)

type UserRepositoryPostgres struct {
	db *sql.DB
}

func NewUserRepositoryPostgres(db *sql.DB) *UserRepositoryPostgres {
	return &UserRepositoryPostgres{db: db}
}

func (r *UserRepositoryPostgres) CreateUserTx(tx *sql.Tx, user *entities.User) error {
	tenantID := user.TenantID
	if tenantID == 0 {
		return tenantctx.ErrMissingTenantContext
	}
	query := `
		INSERT INTO users (tenant_id, name, lastname, email, password, role)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`

	var err error
	if tx != nil {
		err = tx.QueryRow(query, tenantID, user.Name, user.LastName, user.Email, user.Password, user.Role).Scan(&user.ID)
	} else {
		err = r.db.QueryRow(query, tenantID, user.Name, user.LastName, user.Email, user.Password, user.Role).Scan(&user.ID)
	}
	if err != nil {
		return fmt.Errorf("error creating user: %w", err)
	}
	return nil
}

func (r *UserRepositoryPostgres) GetUserByID(id uint) (*entities.User, error) {
	var user entities.User
	query := `SELECT id, tenant_id, name, lastname, email, password, role, COALESCE(is_active, true) FROM users WHERE id = $1`

	err := r.db.QueryRow(query, id).Scan(
		&user.ID,
		&user.TenantID,
		&user.Name,
		&user.LastName,
		&user.Email,
		&user.Password,
		&user.Role,
		&user.IsActive,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("error fetching user by id: %w", err)
	}

	return &user, nil
}

func (r *UserRepositoryPostgres) GetUserByEmail(email string) (*entities.User, error) {
	var user entities.User
	query := `SELECT id, tenant_id, name, lastname, email, password, role, COALESCE(is_active, true) FROM users WHERE LOWER(email) = LOWER($1)`

	err := r.db.QueryRow(query, email).Scan(
		&user.ID,
		&user.TenantID,
		&user.Name,
		&user.LastName,
		&user.Email,
		&user.Password,
		&user.Role,
		&user.IsActive,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("error fetching user by email: %w", err)
	}

	return &user, nil
}

func (r *UserRepositoryPostgres) ListUsers(limit, offset int, nameOrLastname, role string) ([]*entities.User, error) {
	return r.ListUsersScoped(0, true, limit, offset, nameOrLastname, role)
}

func (r *UserRepositoryPostgres) ListUsersScoped(tenantID uint, isGlobal bool, limit, offset int, nameOrLastname, role string) ([]*entities.User, error) {
	query := `SELECT id, tenant_id, name, lastname, email, role, COALESCE(is_active, true) FROM users WHERE 1=1`
	args := []interface{}{}
	argPosition := 1

	if !isGlobal {
		query += fmt.Sprintf(" AND tenant_id = $%d", argPosition)
		args = append(args, tenantID)
		argPosition++
	}

	if nameOrLastname != "" {
		query += fmt.Sprintf(" AND (name ILIKE $%d OR lastname ILIKE $%d OR email ILIKE $%d)", argPosition, argPosition, argPosition)
		args = append(args, "%"+nameOrLastname+"%")
		argPosition++
	}

	if role != "" && role != "all" {
		query += fmt.Sprintf(" AND role = $%d", argPosition)
		args = append(args, role)
		argPosition++
	}

	query += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", argPosition, argPosition+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("error listing users: %w", err)
	}
	defer rows.Close()

	var users []*entities.User
	for rows.Next() {
		var user entities.User
		if err := rows.Scan(&user.ID, &user.TenantID, &user.Name, &user.LastName, &user.Email, &user.Role, &user.IsActive); err != nil {
			return nil, fmt.Errorf("error scanning user row: %w", err)
		}
		users = append(users, &user)
	}
	return users, nil
}

func (r *UserRepositoryPostgres) GetAllUsers() ([]*entities.User, error) {
	return r.GetAllUsersScoped(0, true)
}

func (r *UserRepositoryPostgres) GetAllUsersScoped(tenantID uint, isGlobal bool) ([]*entities.User, error) {
	query := `SELECT id, tenant_id, name, lastname, email, role, COALESCE(is_active, true) FROM users WHERE ($1::boolean = true OR tenant_id = $2) ORDER BY id DESC`

	rows, err := r.db.Query(query, isGlobal, tenantID)
	if err != nil {
		return nil, fmt.Errorf("error getting all users: %w", err)
	}
	defer rows.Close()

	var users []*entities.User
	for rows.Next() {
		var user entities.User
		if err := rows.Scan(&user.ID, &user.TenantID, &user.Name, &user.LastName, &user.Email, &user.Role, &user.IsActive); err != nil {
			return nil, fmt.Errorf("error scanning user: %w", err)
		}
		users = append(users, &user)
	}

	return users, rows.Err()
}

func (r *UserRepositoryPostgres) DeleteUser(tx *sql.Tx, id uint) error {
	query := `DELETE FROM users WHERE id = $1`
	res, err := tx.Exec(query, id)
	if err != nil {
		return fmt.Errorf("error deleting user: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("error checking rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (r *UserRepositoryPostgres) UpdateUser(tx *sql.Tx, user *entities.User) error {
	var (
		res sql.Result
		err error
	)
	if user.Password != "" {
		res, err = tx.Exec(`
			UPDATE users
			SET name = $1, lastname = $2, email = $3, role = $4, password = $5, updated_at = CURRENT_TIMESTAMP
			WHERE id = $6
		`, user.Name, user.LastName, user.Email, user.Role, user.Password, user.ID)
	} else {
		res, err = tx.Exec(`
			UPDATE users
			SET name = $1, lastname = $2, email = $3, role = $4, updated_at = CURRENT_TIMESTAMP
			WHERE id = $5
		`, user.Name, user.LastName, user.Email, user.Role, user.ID)
	}
	if err != nil {
		return fmt.Errorf("error updating user: %w", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("error checking rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (r *UserRepositoryPostgres) CountUsers(nameOrLastname, role string) (int64, error) {
	return r.CountUsersScoped(0, true, nameOrLastname, role)
}

func (r *UserRepositoryPostgres) CountUsersScoped(tenantID uint, isGlobal bool, nameOrLastname, role string) (int64, error) {
	query := `SELECT COUNT(*) FROM users WHERE 1=1`
	args := []interface{}{}
	argPosition := 1

	if !isGlobal {
		query += fmt.Sprintf(" AND tenant_id = $%d", argPosition)
		args = append(args, tenantID)
		argPosition++
	}

	if nameOrLastname != "" {
		query += fmt.Sprintf(" AND (name ILIKE $%d OR lastname ILIKE $%d OR email ILIKE $%d)", argPosition, argPosition, argPosition)
		args = append(args, "%"+nameOrLastname+"%")
		argPosition++
	}
	if role != "" && role != "all" {
		query += fmt.Sprintf(" AND role = $%d", argPosition)
		args = append(args, role)
	}

	var count int64
	if err := r.db.QueryRow(query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("error counting users: %w", err)
	}
	return count, nil
}

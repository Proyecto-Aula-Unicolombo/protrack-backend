package repository

import (
	"database/sql"
	"protrack-backend/internal/app/domain/entities"
)

type UserRepository interface {
	CreateUserTx(tx *sql.Tx, user *entities.User) error
	GetUserByID(id uint) (*entities.User, error)
	GetUserByEmail(email string) (*entities.User, error)
	DeleteUser(tx *sql.Tx, id uint) error
	UpdateUser(tx *sql.Tx, user *entities.User) error
	GetAllUsers() ([]*entities.User, error)
	ListUsers(limit, offset int, NameOrLastname, role string) ([]*entities.User, error)
	CountUsers(nameOrLastname, role string) (int64, error)
}

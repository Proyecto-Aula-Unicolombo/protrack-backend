package entities

type User struct {
	ID       uint
	TenantID uint
	Name     string
	LastName string
	Email    string
	Password string
	Role     string
	IsActive bool
	FCMToken *string
}

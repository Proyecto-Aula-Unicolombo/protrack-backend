package entities

type Sender struct {
	ID           uint
	TenantID     uint
	Name         string
	Document     string
	Address      string
	PhoneNumber  string
	Email        string
	APIKey       string
	APIKeyPrefix string
	IsActive     bool
	UserID       *uint
	PlanTier     string
}

package domain

import (
	"time"

	"github.com/google/uuid"
)

type UserID = uuid.UUID
type TenantID = uuid.UUID

type UserStatus string

const (
	UserStatusActive   UserStatus = "active"
	UserStatusInactive UserStatus = "inactive"
	UserStatusDeleted  UserStatus = "deleted"
)

type User struct {
	ID                    UserID
	TenantID              TenantID
	Email                 string
	Username              string
	DisplayName           string
	DisplayNameOverridden bool
	JobTitle              string
	JobTitleOverridden    bool
	Credentials           map[string]string
	Timezone              string
	Locale                string
	Phone                 string
	SignatureKey          string
	SignatureImageHash    string
	Status                UserStatus
	Provisional           bool
	RecordVersion         int64
	CreatedAt             time.Time
	UpdatedAt             time.Time
	DeletedAt             *time.Time
}

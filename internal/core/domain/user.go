package domain

import (
	"time"

	"github.com/google/uuid"
)

type UserID = uuid.UUID
type TenantID = uuid.UUID

// UserStatus mirrors the user_status PostgreSQL ENUM.
type UserStatus string

const (
	UserStatusActive   UserStatus = "active"
	UserStatusDisabled UserStatus = "disabled" // replaces the old "inactive" value
	UserStatusDeleted  UserStatus = "deleted"
)

// UserSource mirrors the user_source PostgreSQL ENUM.
type UserSource string

const (
	UserSourceLocal     UserSource = "local"
	UserSourceFederated UserSource = "federated"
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
	SignatureKey           string
	SignatureImageHash     string
	Status                UserStatus
	Source                UserSource
	Provisional           bool
	RecordVersion         int64
	CreatedAt             time.Time
	UpdatedAt             time.Time
	DeletedAt             *time.Time
}

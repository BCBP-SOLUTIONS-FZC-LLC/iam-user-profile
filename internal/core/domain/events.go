package domain

import "time"

const (
	EventUserProvisioned         = "UserProvisioned"
	EventUserUpdated             = "UserUpdated"
	EventUserAvailabilityChanged = "UserAvailabilityChanged"
	EventUserDeleted             = "UserDeleted"
)

type DomainEvent struct {
	ID         string
	Type       string
	TenantID   TenantID
	UserID     UserID
	OccurredAt time.Time
	Payload    any
}

type UserProvisionedPayload struct {
	UserID   UserID   `json:"user_id"`
	TenantID TenantID `json:"tenant_id"`
	Email    string   `json:"email"`
	Username string   `json:"username"`
}

type UserUpdatedPayload struct {
	UserID       UserID   `json:"user_id"`
	TenantID     TenantID `json:"tenant_id"`
	Fields       []string `json:"fields"`
	EmailChanged bool     `json:"email_changed,omitempty"`
}

type UserAvailabilityChangedPayload struct {
	UserID     UserID             `json:"user_id"`
	TenantID   TenantID           `json:"tenant_id"`
	Status     AvailabilityStatus `json:"status"`
	DelegateID *UserID            `json:"delegate_id,omitempty"`
}

type UserDeletedPayload struct {
	UserID   UserID   `json:"user_id"`
	TenantID TenantID `json:"tenant_id"`
}

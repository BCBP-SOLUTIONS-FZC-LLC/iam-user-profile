package domain

import (
	"time"

	"github.com/google/uuid"
)

type AvailabilityStatus string

const (
	AvailabilityAvailable AvailabilityStatus = "available"
	AvailabilityBusy      AvailabilityStatus = "busy"
	AvailabilityOOO       AvailabilityStatus = "ooo"
)

type Availability struct {
	UserID   UserID
	TenantID TenantID
	Status   AvailabilityStatus
	OOOFrom  *time.Time
	OOOUntil *time.Time
	// The explicit tag keeps this field's JSON key "DelegateID" (its name before
	// the delegate_user_id rename): domain.Availability is stored as JSON in the
	// up:user cache, so the key must not change while older entries are live.
	DelegateUserID *uuid.UUID `json:"DelegateID"`
	Note           string
	RecordVersion  int64
	UpdatedAt      time.Time
}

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
	UserID        UserID
	TenantID      TenantID
	Status        AvailabilityStatus
	OOOFrom       *time.Time
	OOOUntil      *time.Time
	DelegateID    *uuid.UUID
	Note          string
	RecordVersion int64
	UpdatedAt     time.Time
}

package fixtures

import (
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

// Golden UUIDs — stable across test runs so the Workflow team can reference
// them in their own handler test fixture.
var (
	GoldenAvailabilityUserID     = uuid.MustParse("a0a0a0a0-0000-0000-0000-000000000001")
	GoldenAvailabilityDelegateID = uuid.MustParse("b0b0b0b0-0000-0000-0000-000000000002")
)

// GoldenUserAvailabilityChangedOOO returns the canonical UserAvailabilityChanged
// payload for the OOO-with-delegate case. All five AsyncAPI-documented fields are
// populated. Use this as the authoritative source when building cross-service
// compat tests — Workflow's handler test decodes against these exact values.
func GoldenUserAvailabilityChangedOOO() domain.UserAvailabilityChangedPayload {
	oooFrom := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	oooUntil := time.Date(2026, 11, 7, 17, 0, 0, 0, time.UTC)
	delegateID := GoldenAvailabilityDelegateID
	return domain.UserAvailabilityChangedPayload{
		UserID:         GoldenAvailabilityUserID,
		Status:         domain.AvailabilityOOO,
		OooFrom:        &oooFrom,
		OooUntil:       &oooUntil,
		DelegateUserID: &delegateID,
	}
}

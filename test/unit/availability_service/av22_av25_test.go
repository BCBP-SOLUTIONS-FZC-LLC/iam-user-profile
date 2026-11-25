package availability_service_test

// AV-22 and AV-25: Edge cases for delegate validation.
//
// User Profile service intentionally does NOT check the delegate's current
// availability status (LLD §8.6, §2.3). The service only validates:
//   - delegate user exists (AV-20)
//   - delegate is active/not deleted (AV-17)
//   - delegate belongs to same tenant (AV-18)
//   - delegate is not the same user (AV-19)
//
// Whether the delegate is currently busy, OOO, or has a future overlapping OOO
// window is a Workflow Service concern — User Profile stores the pointer only.

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSetAvailability_AV22_DelegateBusy_Succeeds verifies AV-22:
// A delegate who is currently busy or OOO can still be assigned.
// User Profile does not read the delegate's availability status —
// that routing decision belongs to the Workflow Service (LLD §8.6).
func TestSetAvailability_AV22_DelegateBusy_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	delegateUserID := uuid.New()

	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		// Delegate is active (User Profile only checks user status, not availability status)
		delegateUserID: {ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusActive},
	}}
	seedUser(userRepo, tenantID, userID)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	// Seed the delegate as currently BUSY — User Profile must NOT reject this
	availRepo.Avails[delegateUserID] = &domain.Availability{
		UserID:   delegateUserID,
		TenantID: tenantID,
		Status:   domain.AvailabilityBusy,
	}

	svc := newSvc(availRepo, userRepo)

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})

	require.NoError(t, err,
		"AV-22: assigning a busy delegate must succeed — User Profile does not check delegate's availability status")
	require.NotNil(t, a.DelegateUserID)
	assert.Equal(t, delegateUserID, *a.DelegateUserID,
		"AV-22: delegate_user_id must be stored regardless of delegate's current busy/OOO status")
}

// TestSetAvailability_AV25_DelegateFutureOOO_Succeeds verifies AV-25:
// A delegate who has a future OOO window overlapping the delegation period
// can still be assigned. User Profile never reads the delegate's future OOO
// schedule — that is a Workflow Service routing concern (LLD §2.3).
func TestSetAvailability_AV25_DelegateFutureOOOOverlap_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	delegateUserID := uuid.New()

	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		delegateUserID: {ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusActive},
	}}
	seedUser(userRepo, tenantID, userID)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	// Delegate has a future OOO window — User Profile must NOT reject this
	futureFrom := time.Now().UTC().Add(48 * time.Hour)
	futureUntil := futureFrom.Add(7 * 24 * time.Hour)
	availRepo.Avails[delegateUserID] = &domain.Availability{
		UserID:   delegateUserID,
		TenantID: tenantID,
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &futureFrom,
		OOOUntil: &futureUntil,
	}

	svc := newSvc(availRepo, userRepo)

	// Caller's OOO period overlaps with delegate's future OOO — still accepted
	from := time.Now().UTC()
	until := from.Add(10 * 24 * time.Hour) // overlaps delegate's future OOO window
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})

	require.NoError(t, err,
		"AV-25: delegate with future overlapping OOO must succeed — User Profile does not validate delegate's future OOO schedule")
	require.NotNil(t, a.DelegateUserID)
	assert.Equal(t, delegateUserID, *a.DelegateUserID,
		"AV-25: delegate_user_id must be stored; Workflow Service handles routing when delegate becomes OOO")
}

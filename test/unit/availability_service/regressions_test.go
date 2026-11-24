package availability_service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// Coming back early: a client GETs availability, sets "available" and PUTs
// the already-started window back unchanged. The window must be dropped, or
// the activation sweep (status <> 'ooo' AND ooo_from <= now()) flips the user
// straight back to ooo and re-routes their work to the delegate.
func TestSetAvailability_NonOOO_StartedWindowCleared(t *testing.T) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	tenantID, userID := uuid.New(), uuid.New()
	seedUser(userRepo, tenantID, userID)

	from := time.Now().UTC().Add(-48 * time.Hour)
	until := time.Now().UTC().Add(72 * time.Hour)
	_, err := newSvc(availRepo, userRepo).SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityAvailable, OOOFrom: &from, OOOUntil: &until,
	})
	require.NoError(t, err)
	got := availRepo.Avails[userID]
	assert.Equal(t, domain.AvailabilityAvailable, got.Status)
	assert.Nil(t, got.OOOFrom, "a started window must be cleared when leaving ooo")
	assert.Nil(t, got.OOOUntil)
}

// A future window with a non-ooo status is a scheduled absence and is kept.
func TestSetAvailability_NonOOO_FutureWindowKept(t *testing.T) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	tenantID, userID := uuid.New(), uuid.New()
	seedUser(userRepo, tenantID, userID)

	from := time.Now().UTC().Add(24 * time.Hour)
	until := from.Add(72 * time.Hour)
	_, err := newSvc(availRepo, userRepo).SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy, OOOFrom: &from, OOOUntil: &until,
	})
	require.NoError(t, err)
	require.NotNil(t, availRepo.Avails[userID].OOOFrom)
}

// Availability for a soft-deleted user is 404: SoftDelete hard-deleted the
// row (GDPR) and a write would re-create it.
func TestSetAvailability_DeletedUser_NotFound(t *testing.T) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	tenantID, userID := uuid.New(), uuid.New()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusDeleted}

	_, err := newSvc(availRepo, userRepo).SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{Status: domain.AvailabilityBusy})
	require.ErrorIs(t, err, domain.ErrUserNotFound)
	assert.NotContains(t, availRepo.Avails, userID)
}

// A DelegationEnded for an old delegation (D1, delegate B) arriving after a
// newer one (D2, delegate C) was set up must not wipe C.
func TestClearDelegatePointer_StaleEndedDelegate_NewerDelegateKept(t *testing.T) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	tenantID, delegator, oldDelegate, newDelegate := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	seedUser(userRepo, tenantID, delegator)
	availRepo.Avails[delegator] = &domain.Availability{UserID: delegator, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &newDelegate, RecordVersion: 4}

	svc := newSvc(availRepo, userRepo)
	require.NoError(t, svc.ClearDelegatePointer(context.Background(), tenantID, delegator, &oldDelegate))
	require.NotNil(t, availRepo.Avails[delegator].DelegateUserID)
	assert.Equal(t, newDelegate, *availRepo.Avails[delegator].DelegateUserID, "the newer delegate must survive")

	// The matching DelegationEnded does clear it.
	require.NoError(t, svc.ClearDelegatePointer(context.Background(), tenantID, delegator, &newDelegate))
	assert.Nil(t, availRepo.Avails[delegator].DelegateUserID)
	assert.Equal(t, domain.AvailabilityOOO, availRepo.Avails[delegator].Status, "status is not touched")
}

// Clearing for a soft-deleted delegator writes nothing (the GDPR scrub
// hard-deleted the row), and an empty pointer needs no write either.
func TestClearDelegatePointer_DeletedOrEmpty_NoWrite(t *testing.T) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	tenantID, deleted, empty := uuid.New(), uuid.New(), uuid.New()
	userRepo.users[deleted] = &domain.User{ID: deleted, TenantID: tenantID, Status: domain.UserStatusDeleted}
	seedUser(userRepo, tenantID, empty)

	svc := newSvc(availRepo, userRepo)
	require.NoError(t, svc.ClearDelegatePointer(context.Background(), tenantID, deleted, nil))
	require.NoError(t, svc.ClearDelegatePointer(context.Background(), tenantID, empty, nil))
	assert.Empty(t, availRepo.Avails, "no availability row may be written back")
}

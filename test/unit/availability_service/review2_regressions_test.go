package availability_service_test

// Regressions from the second production-readiness review.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tp(t time.Time) *time.Time { return &t }

func setup(t *testing.T) (*service.AvailabilityService, *fixtures.FakeAvailabilityRepo, uuid.UUID, uuid.UUID) {
	t.Helper()
	tenantID, userID := uuid.New(), uuid.New()
	users := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	users.users[userID] = fixtures.NewUser(tenantID, userID)
	avail := fixtures.NewFakeAvailabilityRepo()
	return newSvc(avail, users), avail, tenantID, userID
}

// A non-ooo status may keep a future window only if it is complete: the
// activation sweep sets status=ooo, which chk_ooo_window rejects without
// ooo_until — the row failed every tick and stalled the sweep for everyone.
func TestSetAvailability_FutureHalfWindowWithNonOOOStatus_Rejected(t *testing.T) {
	t.Parallel()
	svc, _, tenantID, userID := setup(t)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:  domain.AvailabilityAvailable,
		OOOFrom: tp(time.Now().Add(24 * time.Hour)),
	})
	require.ErrorIs(t, err, domain.ErrOOOWindowInvalid)
}

// Scheduling a later, separate absence while one is in progress used to
// overwrite the current window but keep status=ooo — the user stayed OOO,
// with work routed to the new delegate, for the whole gap.
func TestSetAvailability_LaterWindowWhileOOO_Conflict(t *testing.T) {
	t.Parallel()
	svc, avail, tenantID, userID := setup(t)
	now := time.Now().UTC()
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(-24 * time.Hour)), OOOUntil: tp(now.Add(24 * time.Hour))}

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:  domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(30 * 24 * time.Hour)), OOOUntil: tp(now.Add(32 * 24 * time.Hour)),
	})
	require.ErrorIs(t, err, domain.ErrOOOWindowConflict)
	assert.Equal(t, now.Add(24*time.Hour).Unix(), avail.Avails[userID].OOOUntil.Unix(), "current window untouched")
}

// An overlapping future window extends the current absence.
func TestSetAvailability_OverlappingWindowWhileOOO_Extends(t *testing.T) {
	t.Parallel()
	svc, avail, tenantID, userID := setup(t)
	now := time.Now().UTC()
	start := now.Add(-24 * time.Hour)
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: tp(start), OOOUntil: tp(now.Add(24 * time.Hour))}

	got, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:  domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(12 * time.Hour)), OOOUntil: tp(now.Add(72 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityOOO, got.Status)
	assert.Equal(t, start.Unix(), got.OOOFrom.Unix(), "keeps the current start")
	assert.Equal(t, now.Add(72*time.Hour).Unix(), got.OOOUntil.Unix(), "extends to the new end")
}

// An OOO whose window has already ended (expiry sweep not run yet) counts
// as available: the future window is scheduled, not activated now.
func TestSetAvailability_FutureWindowAfterExpiredOOO_Scheduled(t *testing.T) {
	t.Parallel()
	svc, avail, tenantID, userID := setup(t)
	now := time.Now().UTC()
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(-48 * time.Hour)), OOOUntil: tp(now.Add(-time.Hour))}

	got, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:  domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(24 * time.Hour)), OOOUntil: tp(now.Add(48 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, got.Status)
}

// A batch read caches the user without availability; GetAvailability must
// upgrade that entry (Refresh) instead of missing on it for a full TTL.
func TestGetAvailability_UpgradesBatchEntry(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	users := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	users.users[userID] = fixtures.NewUser(tenantID, userID)
	avail := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	userSvc := service.NewUserService(users, avail, fixtures.NewFakePreferencesRepo(), cache, &fixtures.FakeTxRunner{})
	svc := service.NewAvailabilityService(avail, users, cache, nil, &fixtures.FakeTxRunner{})
	ctx := context.Background()

	_, err := userSvc.BatchGetUsers(ctx, tenantID, []uuid.UUID{userID})
	require.NoError(t, err)
	_, err = svc.GetAvailability(ctx, tenantID, userID)
	require.NoError(t, err)

	delete(users.users, userID) // now only the cache can answer
	got, err := svc.GetAvailability(ctx, tenantID, userID)
	require.NoError(t, err, "served from the upgraded entry")
	assert.NotNil(t, got)
}

// staleUsers answers FindByID from a snapshot taken before a soft-delete
// committed; LockLive (inside the tx) sees the deletion.
type staleUsers struct {
	*fakeUserRepo
	snapshot *domain.User
}

func (r *staleUsers) FindByID(context.Context, uuid.UUID, uuid.UUID) (*domain.User, error) {
	return r.snapshot, nil
}

// A delegate-pointer clear racing a GDPR delete must not re-create the
// availability row the delete erased: it becomes a no-op.
func TestClearDelegatePointer_UserDeletedMeanwhile_NoOp(t *testing.T) {
	t.Parallel()
	tenantID, userID, delegate := uuid.New(), uuid.New(), uuid.New()
	users := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	deleted := fixtures.NewUser(tenantID, userID)
	deleted.Status = domain.UserStatusDeleted
	users.users[userID] = deleted
	live := *deleted
	live.Status = domain.UserStatusActive
	avail := fixtures.NewFakeAvailabilityRepo()
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &delegate}
	svc := service.NewAvailabilityService(avail, &staleUsers{fakeUserRepo: users, snapshot: &live}, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	require.NoError(t, svc.ClearDelegatePointer(context.Background(), tenantID, userID, nil))
	assert.Equal(t, &delegate, avail.Avails[userID].DelegateUserID, "nothing written for a deleted user")
}

// An overlapping window that ends before the current one keeps the later end.
func TestSetAvailability_OverlappingShorterWindowWhileOOO_KeepsCurrentEnd(t *testing.T) {
	t.Parallel()
	svc, avail, tenantID, userID := setup(t)
	now := time.Now().UTC()
	end := now.Add(10 * 24 * time.Hour)
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(-24 * time.Hour)), OOOUntil: tp(end)}

	got, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:  domain.AvailabilityOOO,
		OOOFrom: tp(now.Add(24 * time.Hour)), OOOUntil: tp(now.Add(48 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, end.Unix(), got.OOOUntil.Unix())
}

// delegateLockErr fails LockLive for one user, as a database error would.
type delegateLockErr struct {
	*fakeUserRepo
	failFor uuid.UUID
}

func (r *delegateLockErr) LockLive(ctx context.Context, t, u uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	if u == r.failFor {
		return "", errors.New("connection reset")
	}
	return r.fakeUserRepo.LockLive(ctx, t, u, forUpdate)
}

// The delegate is checked under a lock in the write's transaction: missing
// or inactive → 422 invalid_delegate; a database failure is not the
// client's fault and surfaces as is.
func TestSetAvailability_DelegateChecks(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	disabled, missing, broken := uuid.New(), uuid.New(), uuid.New()
	users := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	users.users[userID] = fixtures.NewUser(tenantID, userID)
	d := fixtures.NewUser(tenantID, disabled)
	d.Status = domain.UserStatusDisabled
	users.users[disabled] = d
	users.users[broken] = fixtures.NewUser(tenantID, broken)
	svc := service.NewAvailabilityService(fixtures.NewFakeAvailabilityRepo(), &delegateLockErr{fakeUserRepo: users, failFor: broken},
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	set := func(delegate uuid.UUID) error {
		_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
			Status: domain.AvailabilityBusy, DelegateUserID: &delegate,
		})
		return err
	}

	require.ErrorIs(t, set(disabled), domain.ErrInvalidDelegate)
	require.ErrorIs(t, set(missing), domain.ErrInvalidDelegate)
	err := set(broken)
	require.Error(t, err)
	assert.NotErrorIs(t, err, domain.ErrInvalidDelegate)
}

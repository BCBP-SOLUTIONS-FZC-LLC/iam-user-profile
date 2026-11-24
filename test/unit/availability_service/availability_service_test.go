package availability_service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSvc(availRepo *fixtures.FakeAvailabilityRepo, userRepo *fakeUserRepo) *service.AvailabilityService {
	return service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
}

// seedUser inserts an active user into repo so SetAvailability's user-existence
// guard passes. The service now validates the target user before any other check.
func seedUser(repo *fakeUserRepo, tenantID, userID uuid.UUID) {
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Status: domain.UserStatusActive,
	}
}

// ── fakeUserRepo (minimal — only FindByID needed) ─────────────────────────────

type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}

func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *fakeUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return nil }
func (r *fakeUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *fakeUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *fakeUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *fakeUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *fakeUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *fakeUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *fakeUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── GetAvailability ───────────────────────────────────────────────────────────

func TestGetAvailability_DefaultsToAvailable(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID) // user must exist; GetAvailability now guards
	svc := newSvc(availRepo, userRepo)

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, a.Status)
}

func TestGetAvailability_ReturnsStored(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy,
	}
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(availRepo, userRepo)

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status)
}

// ── SetAvailability ───────────────────────────────────────────────────────────

func TestSetAvailability_Available(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityAvailable,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, a.Status)
}

func TestSetAvailability_OOO_ValidWindow(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(48 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityOOO, a.Status)
}

// ── Future-dated OOO deferral (cross-service bug fix, LLD §8.6a) ─────────────
// A delegation created ahead of its starts_at must not show the user as OOO
// (or route work to their delegate) before the actual leave begins. See
// activate_pending_ooo_test.go for the forward-sweep side of this fix.

func TestSetAvailability_OOO_FutureStart_DoesNotActivateImmediately(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	delegateUserID := uuid.New()
	userRepo.users[delegateUserID] = &domain.User{ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusActive}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	svc := newSvc(availRepo, userRepo)

	from := time.Now().UTC().Add(7 * 24 * time.Hour) // starts_at a week out
	until := from.Add(48 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, a.Status,
		"a future-dated OOO must not flip the displayed status to ooo immediately")
	require.NotNil(t, a.OOOFrom)
	assert.True(t, a.OOOFrom.Equal(from), "the scheduled window must still be persisted for the activation sweep")
	require.NotNil(t, a.OOOUntil)
	assert.True(t, a.OOOUntil.Equal(until))
	require.NotNil(t, a.DelegateUserID)
	assert.Equal(t, delegateUserID, *a.DelegateUserID, "the delegate pointer must still be persisted ahead of activation")
}

func TestSetAvailability_OOO_FutureStart_PreservesCurrentBusyStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	// Current status is 'busy', not the zero-value default 'available' —
	// the deferral must preserve whatever the current status actually is.
	availRepo.Avails[userID] = &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy,
	}
	svc := newSvc(availRepo, userRepo)

	from := time.Now().UTC().Add(7 * 24 * time.Hour)
	until := from.Add(48 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status,
		"a future-dated OOO must preserve the user's actual current status, not force 'available'")
}

func TestSetAvailability_OOO_PastStart_ActivatesImmediately(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC().Add(-1 * time.Hour) // starts_at already passed
	until := from.Add(48 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityOOO, a.Status,
		"a past-dated ooo_from must activate immediately, not defer")
}

func TestSetAvailability_OOO_InvalidWindow(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC().Add(48 * time.Hour) // from AFTER until
	until := time.Now().UTC()
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrOOOWindowInvalid))
}

func TestSetAvailability_OOO_EqualTimesInvalid(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	same := time.Now().UTC()
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &same,
		OOOUntil: &same,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrOOOWindowInvalid))
}

func TestSetAvailability_DelegateNotFound(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	delegateUserID := uuid.New() // not in user repo
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID) // target user must exist; delegate intentionally absent
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidDelegate))
}

func TestSetAvailability_DelegateInactive(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	delegateUserID := uuid.New()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		delegateUserID: {ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusDisabled},
	}}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidDelegate))
}

func TestSetAvailability_DelegateActive_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	delegateUserID := uuid.New()
	userRepo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		delegateUserID: {ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusActive},
	}}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})
	require.NoError(t, err)
	require.NotNil(t, a.DelegateUserID)
	assert.Equal(t, delegateUserID, *a.DelegateUserID)
}

func TestSetAvailability_VersionConflict(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable, RecordVersion: 5,
	}
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(availRepo, userRepo)

	wrongVersion := int64(2)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:          domain.AvailabilityAvailable,
		ExpectedVersion: &wrongVersion,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrVersionConflict))
}

// ── SetAvailability: EventPublisher branch ──────────────────────────────────

func TestSetAvailability_PublishesAvailabilityChangedEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

// ── validateOOOWindow: nil from or until ──────────────────────────────────────

func TestSetAvailability_OOO_NilWindow_Error(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	// Both OOOFrom and OOOUntil nil → triggers nil-pointer guard in validateOOOWindow.
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityOOO,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrOOOWindowInvalid))
}

// ── validateOOOWindow: window exceeds 180 days ────────────────────────────────

func TestSetAvailability_OOO_ExceedsMaxDays_Error(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(181 * 24 * time.Hour) // 181 days > 180-day maximum
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrOOOWindowInvalid))
}

// ── SetAvailability: target user not found ───────────────────────────────────

func TestSetAvailability_TargetUserNotFound(t *testing.T) {
	t.Parallel()
	// Do NOT seed the target user — the service must reject the call before
	// attempting any availability write.
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── SetAvailability: busy status ─────────────────────────────────────────────

// TC: Set busy status (not OOO — no window validation required)
func TestSetAvailability_Busy(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status)
}

// ── SetAvailability: correct expected_version succeeds ────────────────────────

// TC P-09 / availability: matching expected_version allows the upsert
func TestSetAvailability_CorrectExpectedVersion_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable, RecordVersion: 4,
	}
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(availRepo, userRepo)

	correctVersion := int64(4)
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:          domain.AvailabilityBusy,
		ExpectedVersion: &correctVersion,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status)
}

// ── SetAvailability: note field is preserved ──────────────────────────────────

func TestSetAvailability_NotePreserved(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
		Note:   "Focus time — not available for meetings",
	})
	require.NoError(t, err)
	assert.Equal(t, "Focus time — not available for meetings", a.Note)
}

// ── SetAvailability: setting back to available after OOO ─────────────────────

func TestSetAvailability_BackToAvailableAfterOOO(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	from := time.Now().UTC()
	until := from.Add(48 * time.Hour)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID:   userID,
		TenantID: tenantID,
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	}
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(availRepo, userRepo)

	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityAvailable,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, a.Status)
	// OOO fields are cleared by the upsert
	assert.Nil(t, a.OOOFrom, "ooo_from must be cleared when setting back to available")
	assert.Nil(t, a.OOOUntil, "ooo_until must be cleared when setting back to available")
}

// ── SetAvailability: delegate same as user is rejected ───────────────────────

func TestSetAvailability_DelegateSameAsUser_Rejected(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(fixtures.NewFakeAvailabilityRepo(), userRepo)

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &userID, // same as target user
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidDelegate))
}

// ── GetAvailability: result after a write ────────────────────────────────────

func TestGetAvailability_AfterSet_ReturnsUpdatedStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	svc := newSvc(availRepo, userRepo)

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status)
}

// ── SetAvailability: cache.Delete failure is non-fatal ────────────────────────

func TestSetAvailability_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	seedUser(userRepo, tenantID, userID)
	cache := fixtures.NewFailingOnDeleteMockCache(errors.New("cache down"))
	svc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, &fixtures.FakeTxRunner{})

	// Cache delete failure must not propagate — service returns the availability.
	a, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, a.Status)
}

func (r *fakeUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *fakeUserRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

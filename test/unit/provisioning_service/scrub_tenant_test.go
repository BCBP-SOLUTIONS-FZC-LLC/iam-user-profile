package provisioning_service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// GAP-02: TenantOffboarded -> ProvisioningService.ScrubTenant.

// fakeTenantUserLister satisfies port.TenantUserLister for ScrubTenant tests.
type fakeTenantUserLister struct {
	ids []uuid.UUID
	err error
}

func (f *fakeTenantUserLister) ListActiveUserIDs(_ context.Context, _ uuid.UUID) ([]uuid.UUID, error) {
	return f.ids, f.err
}

// failOnSoftDeleteRepo wraps fakeUserRepo so a specific user ID's SoftDelete
// call fails, exercising ScrubTenant's continue-past-one-failure behavior.
type failOnSoftDeleteRepo struct {
	*fakeUserRepo
	failFor uuid.UUID
	failErr error
}

func (r *failOnSoftDeleteRepo) SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error {
	if userID == r.failFor {
		return r.failErr
	}
	return r.fakeUserRepo.SoftDelete(ctx, tenantID, userID)
}

func newScrubSvc(userRepo *fakeUserRepo, lister *fakeTenantUserLister) *service.ProvisioningService {
	svc := service.NewProvisioningService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	if lister != nil {
		svc = svc.WithTenantScrubbing(lister)
	}
	return svc
}

func TestScrubTenant_NotConfigured_ReturnsError(t *testing.T) {
	t.Parallel()
	svc := newScrubSvc(newFakeUserRepo(), nil)

	_, err := svc.ScrubTenant(context.Background(), uuid.New())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not configured")
}

func TestScrubTenant_ListError_Propagates(t *testing.T) {
	t.Parallel()
	listErr := errors.New("db unreachable")
	svc := newScrubSvc(newFakeUserRepo(), &fakeTenantUserLister{err: listErr})

	res, err := svc.ScrubTenant(context.Background(), uuid.New())
	require.Error(t, err)
	assert.ErrorIs(t, err, listErr)
	assert.Zero(t, res.Attempted)
	assert.Zero(t, res.Scrubbed)
}

func TestScrubTenant_NoActiveUsers_ReturnsZeroCounts(t *testing.T) {
	t.Parallel()
	svc := newScrubSvc(newFakeUserRepo(), &fakeTenantUserLister{ids: nil})

	res, err := svc.ScrubTenant(context.Background(), uuid.New())
	require.NoError(t, err)
	assert.Zero(t, res.Attempted)
	assert.Zero(t, res.Scrubbed)
}

func TestScrubTenant_AllSucceed_SoftDeletesEveryUser(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	var ids []uuid.UUID
	for i := 0; i < 3; i++ {
		u := fixtures.NewUser(tenantID, uuid.New())
		repo.users[u.ID] = u
		ids = append(ids, u.ID)
	}
	svc := newScrubSvc(repo, &fakeTenantUserLister{ids: ids})

	res, err := svc.ScrubTenant(context.Background(), tenantID)
	require.NoError(t, err)
	assert.Equal(t, 3, res.Attempted)
	assert.Equal(t, 3, res.Scrubbed)
	for _, id := range ids {
		assert.Equal(t, domain.UserStatusDeleted, repo.users[id].Status,
			"every listed user must be soft-deleted")
	}
}

func TestScrubTenant_OneUserFails_ContinuesAndReturnsFirstError(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	base := newFakeUserRepo()
	var ids []uuid.UUID
	for i := 0; i < 3; i++ {
		u := fixtures.NewUser(tenantID, uuid.New())
		base.users[u.ID] = u
		ids = append(ids, u.ID)
	}
	failFor := ids[1]
	softDeleteErr := errors.New("row locked")
	repo := &failOnSoftDeleteRepo{fakeUserRepo: base, failFor: failFor, failErr: softDeleteErr}
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	).WithTenantScrubbing(&fakeTenantUserLister{ids: ids})

	res, err := svc.ScrubTenant(context.Background(), tenantID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), failFor.String())
	assert.Equal(t, 3, res.Attempted, "every listed user must be attempted despite one failure")
	assert.Equal(t, 2, res.Scrubbed, "the two non-failing users must still be scrubbed")
	assert.Equal(t, domain.UserStatusDeleted, base.users[ids[0]].Status)
	assert.NotEqual(t, domain.UserStatusDeleted, base.users[failFor].Status, "the failing user must not be marked deleted")
	assert.Equal(t, domain.UserStatusDeleted, base.users[ids[2]].Status)
}

// LLD §8.7a (rev 0.54): ScrubTenant replays the per-user SoftDelete, so a
// tenant offboarding emits one UserDeleted per scrubbed user plus one
// UserAvailabilityChanged per still-live delegator whose pointer the J1 sweep
// clears. Downstream queue sizing (user-audit-q etc.) relies on these counts.
func TestScrubTenant_EmitsUserDeletedPerUser(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	var ids []uuid.UUID
	for range 3 {
		u := fixtures.NewUser(tenantID, uuid.New())
		repo.users[u.ID] = u
		ids = append(ids, u.ID)
	}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	).WithTenantScrubbing(&fakeTenantUserLister{ids: ids})

	_, err := svc.ScrubTenant(context.Background(), tenantID)
	require.NoError(t, err)

	deleted := map[string]int{}
	for _, e := range pub.Events() {
		if e.Type == domain.EventUserStatusChanged {
			continue // one per user, alongside its UserDeleted
		}
		require.Equal(t, domain.EventUserDeleted, e.Type, "no delegates configured — only UserDeleted (+ UserStatusChanged) expected")
		deleted[e.Subject]++
	}
	require.Len(t, deleted, len(ids))
	for _, id := range ids {
		assert.Equal(t, 1, deleted[id.String()], "exactly one UserDeleted per scrubbed user")
	}
}

func TestScrubTenant_J1SweepEmitsAvailabilityChangedForLiveDelegator(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	delegate, delegator, other := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	for _, id := range []uuid.UUID{delegate, delegator, other} {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{
		UserID: delegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &delegate,
	}
	pub := fixtures.NewMockEventPublisher()
	// The delegate is scrubbed before its delegator, so the delegator is still
	// live when the sweep runs. (Scrubbed the other way round, the real
	// SoftDelete deletes the delegator's availability row first and the sweep
	// finds nothing.)
	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	).WithTenantScrubbing(&fakeTenantUserLister{ids: []uuid.UUID{delegate, delegator, other}})

	_, err := svc.ScrubTenant(context.Background(), tenantID)
	require.NoError(t, err)

	types := map[string]int{}
	for _, e := range pub.Events() {
		types[e.Type]++
		if e.Type == domain.EventUserAvailabilityChanged {
			assert.Equal(t, delegator.String(), e.Subject)
		}
	}
	assert.Equal(t, 3, types[domain.EventUserDeleted])
	assert.Equal(t, 3, types[domain.EventUserStatusChanged], "one per deleted user")
	assert.Equal(t, 1, types[domain.EventUserAvailabilityChanged])
	assert.Len(t, pub.Events(), 7)
	assert.Nil(t, availRepo.Avails[delegator].DelegateUserID)
}

package user_service_test

// Regressions from the second production-readiness review.

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mgetFailingCache fails MGet the way a 50 ms Valkey timeout does.
type mgetFailingCache struct{ *fixtures.MockCache }

func (c mgetFailingCache) MGet(context.Context, []string) ([][]byte, error) {
	return nil, errors.New("i/o timeout")
}

// A Valkey error on the batch read used to report every requested user as
// missing (200 OK) — the nil result was ranged over and nothing was read
// from the database.
func TestBatchGetUsers_MGetError_ReadsAllFromDatabase(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	for _, id := range ids {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		mgetFailingCache{fixtures.NewMockCache()}, &fixtures.FakeTxRunner{})

	got, err := svc.BatchGetUsers(context.Background(), tenantID, ids)
	require.NoError(t, err)
	require.Len(t, got, 2, "both users found despite the cache error")
}

// BatchGetUsers caches a user without availability. GetUser must not treat
// that as a hit (it returned nil availability), and must upgrade the entry
// — Fill could never replace it.
func TestGetUser_UpgradesBatchEntryWithoutAvailability(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewMockCache()
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, &fixtures.FakeTxRunner{})
	ctx := context.Background()

	_, err := svc.BatchGetUsers(ctx, tenantID, []uuid.UUID{userID})
	require.NoError(t, err)

	_, avail, err := svc.GetUser(ctx, tenantID, userID)
	require.NoError(t, err)
	require.NotNil(t, avail, "availability must be loaded, not the batch entry's nil")

	// The entry now carries availability: served from cache.
	delete(repo.users, userID)
	_, avail, err = svc.GetUser(ctx, tenantID, userID)
	require.NoError(t, err)
	assert.NotNil(t, avail)
}

// raceRepo reports "not found" to the first FindByID, as when the Keycloak
// webhook's Provision commits between a first login's read and its stub write.
type raceRepo struct {
	*fakeUserRepo
	missedOnce bool
}

func (r *raceRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	if !r.missedOnce {
		r.missedOnce = true
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

// The lazy self-provision stub used to be upserted over a user the webhook
// had just provisioned: placeholder email/name, reset availability and
// preferences, and a second UserProvisioned. It must now leave the row alone.
func TestEnsureSelfProvisioned_LosesRaceToProvision_DoesNotOverwrite(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	real := fixtures.NewUser(tenantID, userID)
	real.DisplayName = "Real Name"
	base.users[userID] = real
	repo := &raceRepo{fakeUserRepo: base}
	avail := fixtures.NewFakeAvailabilityRepo()
	ooo := &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy}
	avail.Avails[userID] = ooo
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(repo, avail, fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub})

	got, err := svc.EnsureSelfProvisioned(context.Background(), &requestctx.RequestContext{UserID: userID, TenantID: tenantID})
	require.NoError(t, err)
	assert.Equal(t, "Real Name", got.DisplayName)
	assert.Equal(t, *real.Email, *got.Email)
	assert.Equal(t, domain.AvailabilityBusy, avail.Avails[userID].Status, "availability not reset")
	assert.Empty(t, pub.Events(), "no second UserProvisioned")
}

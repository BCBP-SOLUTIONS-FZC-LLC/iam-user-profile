package user_service_test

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

// casUserRepo behaves like UserRepository's compare-and-swap Update: FindByID
// returns a copy (a snapshot), Update fails with version_conflict unless the
// write's version guard matches the stored row, and bumps record_version.
// beforeUpdate runs once, before the first Update — a concurrent commit
// landing between the service's read and its write.
type casUserRepo struct {
	*fakeUserRepo
	beforeUpdate func(stored *domain.User)
	updates      int
}

func (r *casUserRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	u, err := r.fakeUserRepo.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	cp := *u
	return &cp, nil
}

func (r *casUserRepo) Update(_ context.Context, u *domain.User, expected *int64) error {
	if r.beforeUpdate != nil {
		r.beforeUpdate(r.users[u.ID])
		r.beforeUpdate = nil
	}
	stored := r.users[u.ID]
	r.updates++
	guard := u.RecordVersion
	if expected != nil {
		guard = *expected
	}
	if stored.RecordVersion != guard {
		return domain.NewError(domain.ErrVersionConflict, "record_version mismatch")
	}
	cp := *u
	cp.RecordVersion = stored.RecordVersion + 1
	r.users[u.ID] = &cp
	return nil
}

func newCASUserService(repo *casUserRepo) *service.UserService {
	return service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), &fixtures.FakeTxRunner{})
}

// A profile PATCH racing an IdP disable must not re-enable the account: the
// stale write loses the CAS, and the retry applies the PATCH on top of the
// disabled row.
func TestUpdateUser_ConcurrentDisable_NotReverted(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 1
	repo.users[userID] = u
	repo.beforeUpdate = func(stored *domain.User) {
		cp := *stored
		cp.Status = domain.UserStatusDisabled
		cp.RecordVersion++
		repo.users[userID] = &cp
	}

	name := "New Name"
	got, err := newCASUserService(repo).UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{DisplayName: &name})
	require.NoError(t, err)
	assert.Equal(t, 2, repo.updates, "the conflicting write must be retried once on a fresh snapshot")
	assert.Equal(t, domain.UserStatusDisabled, repo.users[userID].Status, "the concurrent disable must survive")
	assert.Equal(t, "New Name", repo.users[userID].DisplayName)
	assert.Equal(t, "New Name", got.DisplayName)
}

// A caller-pinned expected_version is an If-Match: a conflict is returned,
// never retried.
func TestUpdateUser_PinnedStaleVersion_Conflict_NoRetry(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 3
	repo.users[userID] = u

	name, stale := "x", int64(2)
	_, err := newCASUserService(repo).UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{DisplayName: &name, ExpectedVersion: &stale})
	require.ErrorIs(t, err, domain.ErrVersionConflict)
	assert.Zero(t, repo.updates, "a stale If-Match fails before writing")

	// Even when the PATCH would change nothing.
	same := u.DisplayName
	_, err = newCASUserService(repo).UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{DisplayName: &same, ExpectedVersion: &stale})
	require.ErrorIs(t, err, domain.ErrVersionConflict)
}

// A user write to a soft-deleted row is a 404, not a 500 from the repository.
func TestUpdateUser_DeletedUser_NotFound(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u

	name := "x"
	_, err := newCASUserService(repo).UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{DisplayName: &name})
	require.ErrorIs(t, err, domain.ErrUserNotFound)
}

// While the previous signature awaits erasure, a new one is refused (409):
// its object key is the same, so the reconciler would erase it too.
func TestSignature_ErasurePending_UploadRefused(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = domain.SignatureObjectKey(tenantID, userID)
	u.SignatureErasurePending = true
	repo.users[userID] = u
	svc := newCASUserService(repo)

	require.ErrorIs(t, svc.CheckSignatureWritable(context.Background(), tenantID, userID), domain.ErrSignatureErasurePending)
	_, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID, domain.SignatureObjectKey(tenantID, userID), "hash", "v2", nil)
	require.ErrorIs(t, err, domain.ErrSignatureErasurePending)
	assert.Zero(t, repo.updates)
}

// A delete request racing a profile edit is not undone by it, and repeating
// the request emits no second write.
func TestClearSignature_ConcurrentEdit_PendingSurvives(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = domain.SignatureObjectKey(tenantID, userID)
	u.RecordVersion = 1
	repo.users[userID] = u
	svc := newCASUserService(repo)

	// The profile PATCH reads before the delete request commits, writes after.
	repo.beforeUpdate = func(stored *domain.User) {
		cp := *stored
		cp.SignatureErasurePending = true
		cp.RecordVersion++
		repo.users[userID] = &cp
	}
	name := "edited"
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{DisplayName: &name})
	require.NoError(t, err)
	assert.True(t, repo.users[userID].SignatureErasurePending, "the erasure request must not be reverted by the PATCH")

	before := repo.updates
	require.NoError(t, svc.ClearSignature(context.Background(), tenantID, userID))
	assert.Equal(t, before, repo.updates, "an already-pending erasure needs no second write")
}

// GetUser is the existence gate for child-row writes; a soft-deleted user
// cached by a directory/batch read must still 404 on the cache-hit path.
func TestGetUser_CachedDeletedUser_NotFound(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	cache := fixtures.NewMockCache()
	deleted := fixtures.NewUser(tenantID, userID)
	deleted.Status = domain.UserStatusDeleted
	data, err := encodeUserForCache(deleted)
	require.NoError(t, err)
	require.NoError(t, cache.Set(context.Background(), cache.UserKey(tenantID, userID), data, time.Minute))

	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, &fixtures.FakeTxRunner{})
	_, _, err = svc.GetUser(context.Background(), tenantID, userID)
	require.ErrorIs(t, err, domain.ErrUserNotFound)
}

// findHookRepo runs afterFind once, right after a FindByID returns — a write
// committing between a reader's database read and its cache fill.
type findHookRepo struct {
	*casUserRepo
	afterFind func()
}

func (r *findHookRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	u, err := r.casUserRepo.FindByID(ctx, tenantID, userID)
	if r.afterFind != nil {
		hook := r.afterFind
		r.afterFind = nil
		hook()
	}
	return u, err
}

// The read-through race from the review: GetUser loads the user, a GDPR
// soft-delete commits and invalidates the cache, then GetUser fills the cache
// with its pre-delete snapshot. The invalidation tombstone must block that
// fill, so the next read sees the deletion instead of the erased PII.
func TestGetUser_FillAfterConcurrentDelete_DoesNotCacheStaleUser(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	base := &casUserRepo{fakeUserRepo: newFakeUserRepo()}
	u := fixtures.NewUser(tenantID, userID)
	email := "alice@example.com"
	u.Email = &email
	base.users[userID] = u
	cache := fixtures.NewMockCache()
	repo := &findHookRepo{casUserRepo: base}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, &fixtures.FakeTxRunner{})

	repo.afterFind = func() {
		// The delete commits after the read; its post-commit invalidation runs.
		deleted := *base.users[userID]
		deleted.Status = domain.UserStatusDeleted
		scrubbed := "deleted+" + userID.String() + "@invalid"
		deleted.Email = &scrubbed
		base.users[userID] = &deleted
		require.NoError(t, cache.Invalidate(context.Background(), cache.UserKey(tenantID, userID)))
	}

	got, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err, "the in-flight read returns what it read")
	assert.Equal(t, "alice@example.com", *got.Email)

	cached, err := cache.Get(context.Background(), cache.UserKey(tenantID, userID))
	require.NoError(t, err)
	assert.Nil(t, cached, "the pre-delete snapshot must not have been cached")

	_, _, err = svc.GetUser(context.Background(), tenantID, userID)
	require.ErrorIs(t, err, domain.ErrUserNotFound, "the next read sees the deletion")
}

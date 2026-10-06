package user_service_test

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

// ── GetUser: FindByID error after cache miss ──────────────────────────────────

func TestGetUser_DBError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	dbErr := errors.New("network timeout")
	repo := &alwaysErrorRepo{err: dbErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	_, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── GetUser: avail error propagated ──────────────────────────────────────────

func TestGetUser_AvailError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	availErr := errors.New("avail db error")
	availRepo := &errorAvailRepo{err: availErr}
	svc := service.NewUserService(repo, availRepo, nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	_, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, availErr)
}

// ── BatchGetUsers: FindManyByIDs error ────────────────────────────────────────

func TestBatchGetUsers_FindManyError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	dbErr := errors.New("batch query failed")
	repo := &alwaysErrorRepo{err: dbErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	_, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{uuid.New()})
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── UpdateUser: RunInTx / Update error ───────────────────────────────────────

func TestUpdateUser_UpdateTxError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update tx failed")
	repo := &errorOnUpdateRepoWithUsers{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		updateErr: updateErr,
	}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("new"),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── ClearSignature: Update error ─────────────────────────────────────────────

func TestClearSignature_UpdateError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update failed")
	// Fixture user needs a signature_key so ClearSignature reaches the Update
	// call path (LLD §8.7 K2 early-return short-circuits when no signature
	// exists to erase).
	fixture := fixtures.NewUser(tenantID, userID)
	fixture.SignatureKey = "existing-key"
	fixture.SignatureImageHash = "existing-hash"
	repo := &errorOnUpdateRepoWithUsers{
		users:     map[uuid.UUID]*domain.User{userID: fixture},
		updateErr: updateErr,
	}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	err := svc.ClearSignature(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── EnsureSelfProvisioned: Upsert error ──────────────────────────────────────

func TestEnsureSelfProvisioned_UpsertFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	upsertErr := errors.New("upsert failed")
	repo := &errorOnUpsertRepo{err: upsertErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.Error(t, err)
	assert.ErrorIs(t, err, upsertErr)
}

// ── GetUser: cache.Set failure is non-fatal ───────────────────────────────────

func TestGetUser_CacheSetError_ReturnsUser(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnSetMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	u, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// ── BatchGetUsers: cache.Set failure is non-fatal ─────────────────────────────

func TestBatchGetUsers_CacheSetError_ReturnsUsers(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnSetMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{userID})
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, userID, users[0].ID)
}

// ── EnsureSelfProvisioned: avail.Upsert error inside RunInTx ─────────────────

func TestEnsureSelfProvisioned_AvailUpsertFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availErr := errors.New("avail upsert failed")
	// repo: FindByID returns ErrUserNotFound (triggers provisioning path), Upsert succeeds
	repo := newFakeUserRepo()
	availRepo := &errorOnUpsertAvailRepo2{err: availErr}
	svc := service.NewUserService(repo, availRepo, fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.Error(t, err)
	assert.ErrorIs(t, err, availErr)
}

// ── EnsureSelfProvisioned: prefs.UpsertLLMPrefs error inside RunInTx ──────────

func TestEnsureSelfProvisioned_PrefsUpsertFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsErr := errors.New("prefs upsert failed")
	// repo: FindByID returns ErrUserNotFound, Upsert succeeds
	repo := newFakeUserRepo()
	prefsRepo := &errorOnUpsertLLMPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), upsertErr: prefsErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.Error(t, err)
	assert.ErrorIs(t, err, prefsErr)
}

// ── EnsureSelfProvisioned: cache.Delete failure is non-fatal ─────────────────

func TestEnsureSelfProvisioned_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	rc := fixtures.NewRC(tenantID, userID)
	u, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.True(t, u.Provisional)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type errorAvailRepo struct {
	err error
}

func (r *errorAvailRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return nil, r.err
}
func (r *errorAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return nil
}
func (r *errorAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}
func (r *errorAvailRepo) ResetExpiredOOOAtomic(_ context.Context, _ func(context.Context, *domain.Availability) error) (int, error) {
	return 0, nil
}
func (r *errorAvailRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
	return nil, nil
}

type errorOnUpdateRepoWithUsers struct {
	users     map[uuid.UUID]*domain.User
	updateErr error
}

func (r *errorOnUpdateRepoWithUsers) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpdateRepoWithUsers) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpdateRepoWithUsers) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnUpdateRepoWithUsers) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.updateErr
}
func (r *errorOnUpdateRepoWithUsers) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpdateRepoWithUsers) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *errorOnUpdateRepoWithUsers) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnUpdateRepoWithUsers) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnUpdateRepoWithUsers) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpdateRepoWithUsers) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnUpdateRepoWithUsers) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

type errorOnUpsertRepo struct {
	err error
}

func (r *errorOnUpsertRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpsertRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpsertRepo) Upsert(_ context.Context, _ *domain.User) error           { return r.err }
func (r *errorOnUpsertRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return nil }
func (r *errorOnUpsertRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpsertRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *errorOnUpsertRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnUpsertRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnUpsertRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpsertRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnUpsertRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// errorOnUpsertAvailRepo2: Upsert always fails; FindByUserID succeeds.
type errorOnUpsertAvailRepo2 struct {
	err error
}

func (r *errorOnUpsertAvailRepo2) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable}, nil
}
func (r *errorOnUpsertAvailRepo2) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return r.err
}
func (r *errorOnUpsertAvailRepo2) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}
func (r *errorOnUpsertAvailRepo2) ResetExpiredOOOAtomic(_ context.Context, _ func(context.Context, *domain.Availability) error) (int, error) {
	return 0, nil
}
func (r *errorOnUpsertAvailRepo2) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
	return nil, nil
}

// errorOnUpsertLLMPrefsRepo: UpsertLLMPrefs always fails; other methods delegate to FakePreferencesRepo.
type errorOnUpsertLLMPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	upsertErr error
}

func (r *errorOnUpsertLLMPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return r.upsertErr
}

// ── GetUser: corrupt cache bytes (decode fails, eviction succeeds) ────────────

func TestGetUser_CorruptCacheBytes_FallsThrough(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewMockCache()
	_ = cache.Set(context.Background(), cache.UserKey(tenantID, userID), []byte("not-valid-json"), time.Minute)
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})

	u, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// ── GetUser: corrupt cache bytes + eviction error ─────────────────────────────

func TestGetUser_CorruptCacheBytes_EvictionError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewFailingOnDeleteMockCache(errors.New("delete failed"))
	_ = cache.Set(context.Background(), cache.UserKey(tenantID, userID), []byte("not-valid-json"), time.Minute)
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})

	u, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// ── BatchGetUsers: corrupt cache bytes + eviction error ───────────────────────

func TestBatchGetUsers_CorruptCacheBytes_EvictionError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewFailingOnDeleteMockCache(errors.New("delete failed"))
	_ = cache.Set(context.Background(), cache.UserKey(tenantID, userID), []byte("not-valid-json"), time.Minute)
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})

	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{userID})
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, userID, users[0].ID)
}

// ── UpdateUser: user with nil Credentials (line 182-184) ─────────────────────

func TestUpdateUser_NilCredentials_InitializesMap(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = nil // triggers the nil-map initialization branch
	repo.users[userID] = u
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Credentials: map[string]string{"cert": "AWS-SAA"},
	})
	require.NoError(t, err)
	assert.Equal(t, "AWS-SAA", updated.Credentials["cert"])
}

// ── EnsureSelfProvisioned: SetNX error (cache unavailable) (line 290-295) ────

// When SetNX returns an error (cache down), EnsureSelfProvisioned proceeds without
// the distributed lock. This covers the `lockErr != nil` branch.
func TestEnsureSelfProvisioned_SetNXError_ProceedsWithoutLock(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	// Cache that fails on SetNX (simulates Valkey unavailable)
	cache := fixtures.NewFailingOnSetMockCache(errors.New("valkey down"))
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	u, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err, "cache failure must not block provisioning")
	assert.Equal(t, userID, u.ID)
	assert.True(t, u.Provisional)
}

// ── EnsureSelfProvisioned: SetNX returns false (lock not acquired) (line 295-299) ─

// When another goroutine holds the lock (SetNX = false, no error), the loser re-reads
// the DB row the winner created. This covers the `!acquired` branch.
// The user must NOT exist on the first FindByID call but MUST appear on the second call
// (simulating the winner having provisioned between the two reads).
func TestEnsureSelfProvisioned_LockNotAcquired_ReadsExistingRow(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	// Repo that returns ErrUserNotFound on the first FindByID call, then
	// returns the user on the second call (simulates winner creating the row).
	existing := fixtures.NewUser(tenantID, userID)
	existing.Provisional = false
	repo := &firstCallNotFoundRepo{
		user:      existing,
		callCount: 0,
	}

	// Cache that returns false for SetNX (lock already held by winner)
	cache := &lockNotAcquiredCache{MockCache: fixtures.NewMockCache()}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	u, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// lockNotAcquiredCache wraps MockCache but always returns false from SetNX
// (simulates the "lock already held" case without returning an error).
type lockNotAcquiredCache struct {
	*fixtures.MockCache
}

func (c *lockNotAcquiredCache) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return false, nil // lock not acquired — another goroutine holds it
}

// firstCallNotFoundRepo: first FindByID call returns ErrUserNotFound,
// subsequent calls return the stored user. Simulates the race where the winner
// creates the row between the loser's first read and its SetNX call.
type firstCallNotFoundRepo struct {
	user      *domain.User
	callCount int
}

func (r *firstCallNotFoundRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	r.callCount++
	if r.callCount == 1 {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found on first call")
	}
	return r.user, nil
}
func (r *firstCallNotFoundRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *firstCallNotFoundRepo) Upsert(_ context.Context, u *domain.User) error { return nil }
func (r *firstCallNotFoundRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return nil
}
func (r *firstCallNotFoundRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *firstCallNotFoundRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *firstCallNotFoundRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *firstCallNotFoundRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *firstCallNotFoundRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *firstCallNotFoundRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *firstCallNotFoundRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

func (r *errorOnUpdateRepoWithUsers) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *errorOnUpdateRepoWithUsers) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

func (r *errorOnUpsertRepo) Insert(_ context.Context, _ *domain.User) (bool, error) {
	return false, r.err
}

func (r *errorOnUpsertRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

func (r *firstCallNotFoundRepo) Insert(_ context.Context, _ *domain.User) (bool, error) {
	return true, nil
}

func (r *firstCallNotFoundRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

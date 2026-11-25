package user_service_test

// Coverage-closing tests for user_service.GetSignatureRef branches that were
// not hit by the primary v10 suite: corrupt cache entry (decode error →
// evict + fall through to DB) and helpers.derefString(nil).

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── LLD-v10 T-43: GetSignatureRef falls through on corrupt cache entry ───────

// corruptCache overrides Get to return non-JSON bytes so the Unmarshal branch
// in GetSignatureRef fails and the code falls through to FindByID + evicts
// the bad key.
type corruptCache struct {
	*fixtures.MockCache
	deleted []string
}

func (c *corruptCache) Get(_ context.Context, _ string) ([]byte, error) {
	return []byte("{not valid json"), nil
}
func (c *corruptCache) Delete(ctx context.Context, keys ...string) error {
	c.deleted = append(c.deleted, keys...)
	return c.MockCache.Delete(ctx, keys...)
}

func TestGetSignatureRef_CorruptCacheEntry_EvictsAndFallsThrough(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "t/u/signature"
	u.SignatureImageHash = "abc"

	repo := newFakeUserRepo()
	repo.users[userID] = u

	cache := &corruptCache{MockCache: fixtures.NewMockCache()}
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, cache,
		&fixtures.FakeTxRunner{},
	)

	ref, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "t/u/signature", ref.ObjectKey, "must fall through to DB after decode error")
	assert.NotEmpty(t, cache.deleted, "corrupt cache entry must be evicted")
}

// ── LLD-v10 T-44: GetSignatureRef with empty signature_key does not cache ────

func TestGetSignatureRef_NoSignature_SkipsCacheWrite(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	// No signature — SignatureKey is empty string.

	repo := newFakeUserRepo()
	repo.users[userID] = u

	cache := fixtures.NewMockCache()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, cache,
		&fixtures.FakeTxRunner{},
	)

	ref, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.NoError(t, err, "no signature is not an error")
	assert.Empty(t, ref.ObjectKey, "no signature: empty object key")
	assert.Empty(t, ref.Hash, "no signature: empty hash")
	assert.Empty(t, ref.VersionID, "no signature: empty version id")

	// No negative-cache entry: the up:sig key must stay empty.
	cached, err := cache.Get(context.Background(), cache.SignatureKey(tenantID, userID))
	require.NoError(t, err)
	assert.Nil(t, cached, "an empty ref must not be written to the signature cache")
}

// ── LLD-v10 T-77: UpdateUser federated + display_name auto-sets override ────

func TestUpdateUser_Federated_DisplayName_AutoOverrides(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.Source = domain.UserSourceFederated
	u.DisplayName = "IdP Name"
	u.DisplayNameOverridden = false

	repo := newFakeUserRepo()
	repo.users[userID] = u

	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
	)

	newName := "My Custom Name"
	out, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: &newName,
	})
	require.NoError(t, err)
	assert.Equal(t, "My Custom Name", out.DisplayName)
	assert.True(t, out.DisplayNameOverridden,
		"federated user PATCH must auto-set _overridden so next IdP sync does not clobber")
}

// ── LLD-v10 T-78: UpdateUser federated + job_title auto-sets override ───────

func TestUpdateUser_Federated_JobTitle_AutoOverrides(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.Source = domain.UserSourceFederated
	u.JobTitle = "IdP Title"
	u.JobTitleOverridden = false

	repo := newFakeUserRepo()
	repo.users[userID] = u

	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
	)

	newTitle := "My Custom Title"
	out, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		JobTitle: &newTitle,
	})
	require.NoError(t, err)
	assert.Equal(t, "My Custom Title", out.JobTitle)
	assert.True(t, out.JobTitleOverridden)
}

// ── LLD-v10 T-79: GetSignatureRef cache-hit path returns without DB read ────

type primedCache struct {
	*fixtures.MockCache
	primedKey string
	primedVal []byte
}

func (c *primedCache) Get(ctx context.Context, key string) ([]byte, error) {
	if key == c.primedKey {
		return c.primedVal, nil
	}
	return c.MockCache.Get(ctx, key)
}

func TestGetSignatureRef_CacheHit_SkipsDB(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	// Pre-encode a valid SignatureRef into the cache under the exact key.
	primed := service.SignatureRef{ObjectKey: "t/u/sig", Hash: "abc"}
	raw, _ := json.Marshal(primed)

	// Empty repo: if the cache-hit path fires, FindByID is never called.
	repo := newFakeUserRepo()

	mock := fixtures.NewMockCache()
	cache := &primedCache{
		MockCache: mock,
		primedKey: mock.SignatureKey(tenantID, userID),
		primedVal: raw,
	}
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{},
	)

	ref, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "t/u/sig", ref.ObjectKey)
	assert.Equal(t, "abc", ref.Hash)
}

// ── LLD-v10 T-75: GetSignatureRef with cache.Set failure still returns ref ──

// The cache.Set best-effort back-fill fails; the function must not surface
// the error to the caller — the DB read already succeeded.
func TestGetSignatureRef_CacheSetError_ReturnsRef(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "t/u/signature"
	u.SignatureImageHash = "abc"

	repo := newFakeUserRepo()
	repo.users[userID] = u

	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnSetMockCache(errors.New("cache write refused")),
		&fixtures.FakeTxRunner{},
	)

	ref, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.NoError(t, err, "cache.Set failure must be swallowed")
	assert.Equal(t, "t/u/signature", ref.ObjectKey)
}

// ── LLD §8.7 K2: GetSignatureRef masks key while erasure is pending ─────────

// SignatureErasurePending=true means the row is between DELETE and the
// reconciler's confirmed S3 erasure. Read-path must return an empty ref so
// callers can't retrieve the object during the erasure window.
func TestGetSignatureRef_ErasurePending_ReturnsEmptyRef(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "t/u/signature"
	u.SignatureImageHash = "abc"
	u.SignatureErasurePending = true

	repo := newFakeUserRepo()
	repo.users[userID] = u

	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
	)

	ref, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, ref.ObjectKey, "erasure-pending row must not leak the S3 key")
	assert.Empty(t, ref.Hash)
}

// ── LLD-v10 T-45: GetSignatureRef propagates FindByID error ─────────────────

func TestGetSignatureRef_FindByIDError_Propagates(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	repo := newFakeUserRepo() // empty → FindByID returns ErrUserNotFound
	cache := fixtures.NewMockCache()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, cache,
		&fixtures.FakeTxRunner{},
	)

	_, err := svc.GetSignatureRef(context.Background(), tenantID, userID)
	require.Error(t, err)
	de, ok := err.(*domain.DomainError)
	require.True(t, ok, "error must be a DomainError")
	assert.Equal(t, domain.ErrUserNotFound.Error(), de.Code)
}

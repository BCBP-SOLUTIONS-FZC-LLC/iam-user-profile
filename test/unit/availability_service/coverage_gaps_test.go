package availability_service_test

// Coverage-closing tests for AvailabilityService.GetAvailability cache paths:
//   • corrupt cache entry → evict + fall through
//   • cached user with Status=deleted → 404 (guard triggers)
//   • cached entry with availability populated → return without DB read

import (
	"context"
	"encoding/json"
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

// cacheHitStub returns pre-baked bytes on Get(userKey) so the cache-hit path
// in GetAvailability fires. Other cache calls fall through to MockCache.
type cacheHitStub struct {
	*fixtures.MockCache
	hitKey   string
	hitValue []byte
	deleted  []string
}

func (c *cacheHitStub) Get(ctx context.Context, key string) ([]byte, error) {
	if key == c.hitKey {
		return c.hitValue, nil
	}
	return c.MockCache.Get(ctx, key)
}
func (c *cacheHitStub) Delete(ctx context.Context, keys ...string) error {
	c.deleted = append(c.deleted, keys...)
	return c.MockCache.Delete(ctx, keys...)
}

// The GetAvailability code decodes cached bytes via
// service.decodeCachedUserProfile (unexported). The wire shape is exactly:
//
//	{ "user": <domain.User>, "avail": <domain.Availability?> }
type cachedProfile struct {
	User         *domain.User         `json:"user"`
	Availability *domain.Availability `json:"avail,omitempty"`
}

// ── LLD-v10 T-46: cached user Status=deleted returns 404 via GetAvailability ─

func TestGetAvailability_CachedDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	// The DB says ACTIVE: only the cache layer can produce the 404, and the
	// counting repos prove no DB read happens.
	repo := &countingUserRepo{fakeUserRepo: &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: fixtures.NewUser(tenantID, userID),
	}}}
	availRepo := &countingAvailRepo{FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo()}

	profile := cachedProfile{
		User: &domain.User{
			ID: userID, TenantID: tenantID,
			Status: domain.UserStatusDeleted, RecordVersion: 1,
		},
	}
	raw, _ := json.Marshal(profile)
	cache := &cacheHitStub{
		MockCache: fixtures.NewMockCache(),
		hitKey:    fixtures.NewMockCache().UserKey(tenantID, userID),
		hitValue:  raw,
	}
	svc := service.NewAvailabilityService(availRepo, repo, cache, nil, &fixtures.FakeTxRunner{})

	_, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.Error(t, err)
	de, ok := err.(*domain.DomainError)
	require.True(t, ok)
	assert.Equal(t, domain.ErrUserNotFound.Error(), de.Code)
	assert.Zero(t, repo.findByIDCalls, "tombstone guard must fire at the cache layer, without a users read")
	assert.Zero(t, availRepo.findCalls, "no availability read either")
}

// countingUserRepo / countingAvailRepo count the DB reads GetAvailability makes.
type countingUserRepo struct {
	*fakeUserRepo
	findByIDCalls int
}

func (r *countingUserRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	r.findByIDCalls++
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

type countingAvailRepo struct {
	*fixtures.FakeAvailabilityRepo
	findCalls int
}

func (r *countingAvailRepo) FindByUserID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	r.findCalls++
	return r.FakeAvailabilityRepo.FindByUserID(ctx, tenantID, userID)
}

// ── LLD-v10 T-76: SweepExpiredOOO with nil publisher uses legacy path ────────
//
// When constructed without an event publisher (tests, dev tools),
// SweepExpiredOOO falls back to ResetExpiredOOO which is non-transactional.
// The fallback logs a warning and returns the count of reset rows.

// legacyExpiredAvailRepo returns a fixed list from ResetExpiredOOO and
// records that ResetExpiredOOOAtomic was NOT called.
type legacyExpiredAvailRepo struct {
	*fixtures.FakeAvailabilityRepo
	expired []*domain.Availability
}

func (r *legacyExpiredAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return r.expired, nil
}

func TestSweepExpiredOOO_NilPublisher_UsesLegacyPath(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userA, userB := uuid.New(), uuid.New()
	availRepo := &legacyExpiredAvailRepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: userA, TenantID: tenantID, Status: domain.AvailabilityAvailable},
			{UserID: userB, TenantID: tenantID, Status: domain.AvailabilityAvailable},
		},
	}
	// nil publisher → legacy path is taken.
	svc := service.NewAvailabilityService(
		availRepo, &fakeUserRepo{users: map[uuid.UUID]*domain.User{}},
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{},
	)

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count, "both fake-expired rows counted as reset")
}

// ── LLD-v10 T-81: cached user without availability falls through to DB ──────
//
// LLD §8.8.4 cache path: if the up:user projection was populated by
// BatchGetUsers (no availability) the code falls through to FindByUserID
// rather than returning nil.

func TestGetAvailability_CachedUserNoAvailability_FallsThroughToDB(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)}}
	availRepo := &countingAvailRepo{FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo()}
	// The DB holds a real OOO record; the result must be exactly this row.
	from := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	until := from.Add(72 * time.Hour)
	delegate := uuid.New()
	seeded := &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: &from, OOOUntil: &until, DelegateUserID: &delegate, Note: "on leave", RecordVersion: 4,
	}
	availRepo.Avails[userID] = seeded

	// Cached profile has User but no Availability — the code must fall through.
	profile := cachedProfile{
		User: &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, RecordVersion: 1},
	}
	raw, _ := json.Marshal(profile)
	cache := &cacheHitStub{
		MockCache: fixtures.NewMockCache(),
		hitKey:    fixtures.NewMockCache().UserKey(tenantID, userID),
		hitValue:  raw,
	}
	svc := service.NewAvailabilityService(availRepo, repo, cache, nil, &fixtures.FakeTxRunner{})

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, 1, availRepo.findCalls, "availability-less cache entry must fall through to the DB read")
	assert.Same(t, seeded, a, "the DB row is returned, not a default")
	assert.Equal(t, domain.AvailabilityOOO, a.Status)
	assert.Equal(t, delegate, *a.DelegateUserID)
}

// ── LLD-v10 T-82: GetAvailability with cache.Set failure still returns ──────

func TestGetAvailability_CacheSetError_ReturnsAvailability(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)}}
	availRepo := fixtures.NewFakeAvailabilityRepo()

	svc := service.NewAvailabilityService(
		availRepo, repo,
		fixtures.NewFailingOnSetMockCache(errors.New("cache write refused")), nil,
		&fixtures.FakeTxRunner{},
	)

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err, "cache.Set failure must be swallowed")
	require.NotNil(t, a)
}

// ── LLD-v10 T-84: GetAvailability cache-hit returns availability from cache ─
//
// Covers the `if a != nil { return a }` fast-return branch when the up:user
// projection was populated by GetUser and carries both user and availability.

func TestGetAvailability_CachedWithAvailability_ReturnsFromCache(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{}}
	availRepo := fixtures.NewFakeAvailabilityRepo()

	profile := cachedProfile{
		User: &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, RecordVersion: 1},
		Availability: &domain.Availability{
			UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		},
	}
	raw, _ := json.Marshal(profile)
	cache := &cacheHitStub{
		MockCache: fixtures.NewMockCache(),
		hitKey:    fixtures.NewMockCache().UserKey(tenantID, userID),
		hitValue:  raw,
	}
	svc := service.NewAvailabilityService(availRepo, repo, cache, nil, &fixtures.FakeTxRunner{})

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	require.NotNil(t, a)
	assert.Equal(t, domain.AvailabilityOOO, a.Status,
		"cache-hit branch must return the cached availability without touching DB")
}

// ── LLD-v10 T-85: SweepExpiredOOO legacy path with ResetExpiredOOO error ────

type legacyErrRepo struct {
	*fixtures.FakeAvailabilityRepo
	err error
}

func (r *legacyErrRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, r.err
}

func TestSweepExpiredOOO_LegacyPath_ResetError_Propagates(t *testing.T) {
	t.Parallel()
	availRepo := &legacyErrRepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		err:                  errors.New("db unreachable"),
	}
	svc := service.NewAvailabilityService(
		availRepo, &fakeUserRepo{users: map[uuid.UUID]*domain.User{}},
		fixtures.NewMockCache(), nil, // nil pub → legacy path
		&fixtures.FakeTxRunner{},
	)
	count, err := svc.SweepExpiredOOO(context.Background())
	require.Error(t, err)
	assert.Equal(t, int64(0), count)
	assert.ErrorIs(t, err, availRepo.err)
}

// ── LLD-v10 T-83: SweepExpiredOOO legacy path cache.Delete failure ──────────

// cacheDeleteFailAvailRepo returns one expired row from ResetExpiredOOO and
// pairs with a cache that fails on Delete. The legacy-path branch iterates
// over the returned slice and calls cache.Delete for each — errors are
// swallowed.
func TestSweepExpiredOOO_LegacyPath_CacheDeleteError_Swallowed(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := &legacyExpiredAvailRepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable},
		},
	}
	svc := service.NewAvailabilityService(
		availRepo, &fakeUserRepo{users: map[uuid.UUID]*domain.User{}},
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")), nil, // nil pub → legacy path
		&fixtures.FakeTxRunner{},
	)
	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
}

// ── LLD-v10 T-47: corrupt cache entry evicted; falls through to DB ───────────

func TestGetAvailability_CorruptCache_EvictsAndFallsThrough(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)}}
	availRepo := fixtures.NewFakeAvailabilityRepo()

	cache := &cacheHitStub{
		MockCache: fixtures.NewMockCache(),
		hitKey:    fixtures.NewMockCache().UserKey(tenantID, userID),
		hitValue:  []byte("{not valid json"),
	}
	svc := service.NewAvailabilityService(availRepo, repo, cache, nil, &fixtures.FakeTxRunner{})

	a, err := svc.GetAvailability(context.Background(), tenantID, userID)
	require.NoError(t, err)
	require.NotNil(t, a, "must fall through to synthetic default availability")
	assert.NotEmpty(t, cache.deleted, "corrupt entry must be evicted")
}

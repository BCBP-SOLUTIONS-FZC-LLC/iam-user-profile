package helpers_test

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── cacheTTL via GetLLMContext (only caller) ──────────────────────────────────

func TestCacheTTL_CalledByLLMContextService(t *testing.T) {
	t.Parallel()
	// GetLLMContext calls cacheTTL; verifying no panic and result is set.
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, Templates: []string{}, ContextDocuments: []string{},
	}
	userRepo := &minimalUserRepo{user: &domain.User{
		ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{},
	}}
	cache := fixtures.NewMockCache()
	svc := service.NewLLMContextService(userRepo, fixtures.NewFakeAvailabilityRepo(), prefsRepo, cache)

	_, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)

	// Verify cache was written (cacheTTL was called)
	key := cache.LLMContextKey(tenantID, userID)
	cached, err := cache.Get(context.Background(), key)
	require.NoError(t, err)
	assert.NotNil(t, cached, "cache should be populated after GetLLMContext")
}

// ── decodeCachedUserProfile: unmarshal error ──────────────────────────────────

func TestGetUser_CorruptCache_EvictsAndFallsThrough(t *testing.T) {
	t.Parallel()
	// Corrupt cache entry must be evicted; GetUser falls through to DB and
	// returns the user without error (defensive decode — Issue 5 hardening).
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	_ = cache.Set(context.Background(), cache.UserKey(tenantID, userID), []byte("not-json"), time.Minute)

	repo := &minimalUserRepo{user: fixtures.NewUser(tenantID, userID)}
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{},
	)

	u, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err, "corrupt cache entry must not surface an error — evict and fall through to DB")
	require.NotNil(t, u)
	assert.Equal(t, userID, u.ID, "DB fallback must return the correct user")
}

// ── validateLocale: single-char locale ───────────────────────────────────────

func TestUpdateUser_SingleCharLocale_Invalid(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &minimalUserRepo{user: fixtures.NewUser(tenantID, userID)}
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
	)

	locale := "x" // len < 2
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Locale: &locale,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrInvalidLocale)
}

// ── actorFromContext: uses caller's UserID when RC is present ─────────────────

// actorFromContext is unexported; exercise it indirectly through UpdateUser which
// calls buildUserUpdatedEvent(txCtx, …) → actorFromContext(txCtx).
// When txCtx carries a RequestContext with a non-Nil UserID, the Actor on the
// published event must equal that UserID — not the "iam-system" sentinel.
func TestActorFromContext_ValidRC_ReturnsUserID(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := &minimalUserRepo{user: fixtures.NewUser(tenantID, targetID)}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	// The outer context carries the caller's RC (callerID != uuid.Nil).
	callerCtx := requestctx.WithContext(context.Background(), &requestctx.RequestContext{
		UserID:   callerID,
		TenantID: tenantID,
	})
	displayName := "Updated"
	_, err := svc.UpdateUser(callerCtx, tenantID, targetID, service.UpdateUserInput{
		DisplayName: &displayName,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, callerID.String(), events[0].Actor,
		"actor must be the caller's UserID when RequestContext is present in context")
}

// When the RC carries the iam-system role, actorFromContext returns the
// ActorSystem sentinel instead of the caller's UserID. This exercises the
// early-return branch at helpers.go:61.
func TestActorFromContext_IamSystemRole_ReturnsActorSystem(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := &minimalUserRepo{user: fixtures.NewUser(tenantID, targetID)}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	callerCtx := requestctx.WithContext(context.Background(), &requestctx.RequestContext{
		UserID:   callerID,
		TenantID: tenantID,
		Roles:    []string{"iam-system"},
	})
	displayName := "Updated"
	_, err := svc.UpdateUser(callerCtx, tenantID, targetID, service.UpdateUserInput{
		DisplayName: &displayName,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.ActorSystem, events[0].Actor,
		"iam-system role must produce ActorSystem-attributed events, not the caller's UserID")
}

// actorFromContext falls back to ActorSystem when there is no RequestContext
// in the context (background worker path). Covers the final `return
// domain.ActorSystem` statement that TestActorFromContext_ValidRC does not
// reach because that test always supplies a RC.
func TestActorFromContext_NoRC_FallsBackToActorSystem(t *testing.T) {
	t.Parallel()
	tenantID, targetID := uuid.New(), uuid.New()
	repo := &minimalUserRepo{user: fixtures.NewUser(tenantID, targetID)}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	// context.Background() has NO RequestContext — mimics a background worker.
	displayName := "Updated"
	_, err := svc.UpdateUser(context.Background(), tenantID, targetID, service.UpdateUserInput{
		DisplayName: &displayName,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.ActorSystem, events[0].Actor,
		"actor must fall back to ActorSystem when no RequestContext is present")
}

// ── helper ────────────────────────────────────────────────────────────────────

type minimalUserRepo struct {
	user *domain.User
}

func (r *minimalUserRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	if r.user == nil {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return r.user, nil
}
func (r *minimalUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *minimalUserRepo) Upsert(_ context.Context, _ *domain.User) error { return nil }
func (r *minimalUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return nil
}
func (r *minimalUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *minimalUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *minimalUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *minimalUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *minimalUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *minimalUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *minimalUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

func (r *minimalUserRepo) Insert(_ context.Context, _ *domain.User) (bool, error) { return true, nil }

func (r *minimalUserRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

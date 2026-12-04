package llm_context_service_test

import (
	"context"
	"encoding/json"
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

func newSvc(userRepo *fakeUserRepo) *service.LLMContextService {
	return service.NewLLMContextService(userRepo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache())
}

// ── fakeUserRepo ──────────────────────────────────────────────────────────────

type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
	err   error
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if r.err != nil {
		return nil, r.err
	}
	u, ok := r.users[userID]
	if !ok {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return u, nil
}
func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error           { r.users[u.ID] = u; return nil }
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

// ── tests ─────────────────────────────────────────────────────────────────────

func TestGetLLMContext_FromDB(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, DisplayName: "Alice", JobTitle: "Eng",
			Timezone: "UTC", Locale: "en-US", Status: domain.UserStatusActive,
			Credentials: map[string]string{}},
	}}
	svc := newSvc(repo)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", lc.DisplayName)
	assert.Equal(t, "Eng", lc.JobTitle)
	assert.Equal(t, domain.AvailabilityAvailable, lc.AvailabilityStatus)
	assert.False(t, lc.Deleted)
}

// A soft-deleted row is still returned (scrubbed); the Deleted flag marks it.
func TestGetLLMContext_SoftDeletedUser_FlagsDeleted(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, DisplayName: "Deleted user",
			Timezone: "UTC", Locale: "en-US", Status: domain.UserStatusDeleted,
			Credentials: map[string]string{}},
	}}
	lc, err := newSvc(repo).GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.True(t, lc.Deleted)
}

func TestGetLLMContext_CacheHit(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	svc := service.NewLLMContextService(
		&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)},
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		cache,
	)

	// Pre-warm cache
	lc := &domain.LLMContext{UserID: userID, TenantID: tenantID, DisplayName: "Cached"}
	raw, _ := json.Marshal(lc)
	_ = cache.Set(context.Background(), cache.LLMContextKey(tenantID, userID), raw, 0)

	got, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "Cached", got.DisplayName)
}

func TestGetLLMContext_UserNotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)})

	_, err := svc.GetLLMContext(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

func TestGetLLMContext_UserRepoError(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repoErr := errors.New("db connection lost")
	svc := newSvc(&fakeUserRepo{users: make(map[uuid.UUID]*domain.User), err: repoErr})

	_, err := svc.GetLLMContext(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.ErrorIs(t, err, repoErr)
}

func TestGetLLMContext_AvailabilityRepoError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availErr := errors.New("avail db error")
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, &errorAvailRepo{err: availErr}, fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache())

	_, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, availErr)
}

func TestGetLLMContext_PrefsRepoError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsErr := errors.New("prefs db error")
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, fixtures.NewFakeAvailabilityRepo(), &errorPrefsRepo{err: prefsErr}, fixtures.NewMockCache())

	_, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, prefsErr)
}

func TestGetLLMContext_CopiesPreferences(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID,
		PreferredModel: "claude-sonnet-4-6", WritingTone: "formal",
		Templates: []string{"tmpl-1"}, ContextDocuments: []string{"doc-1"},
	}
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Timezone: "Asia/Dubai",
			Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, fixtures.NewFakeAvailabilityRepo(), prefsRepo, fixtures.NewMockCache())

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", lc.PreferredModel)
	assert.Equal(t, "formal", lc.WritingTone)
	assert.Equal(t, []string{"tmpl-1"}, lc.Templates)
	assert.Equal(t, "Asia/Dubai", lc.Timezone)
}

// ── error fakes ───────────────────────────────────────────────────────────────

type errorAvailRepo struct{ err error }

func (r *errorAvailRepo) FindByUserID(_ context.Context, _, _ uuid.UUID) (*domain.Availability, error) {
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

type errorPrefsRepo struct{ err error }

func (r *errorPrefsRepo) FindLLMPrefs(_ context.Context, _, _ uuid.UUID) (*domain.LLMPreferences, error) {
	return nil, r.err
}
func (r *errorPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return nil
}
func (r *errorPrefsRepo) FindNotifPrefs(_ context.Context, _, _ uuid.UUID) ([]*domain.NotificationPreference, error) {
	return nil, nil
}
func (r *errorPrefsRepo) ReplaceNotifPrefs(_ context.Context, _, _ uuid.UUID, _ []*domain.NotificationPreference) error {
	return nil
}

// ── GetLLMContext: cache.Set failure is non-fatal ─────────────────────────────

func TestGetLLMContext_CacheSetError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnSetMockCache(errors.New("cache down")),
	)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, lc.UserID)
}

func TestGetLLMContext_AvailabilityStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
	}
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, availRepo, fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache())

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityOOO, lc.AvailabilityStatus)
}

// ── GetLLMContext: corrupt cache bytes (decode fails, eviction succeeds) ──────

func TestGetLLMContext_CorruptCacheBytes_FallsThrough(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	_ = cache.Set(context.Background(), cache.LLMContextKey(tenantID, userID), []byte("not-valid-json"), time.Minute)
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, lc.UserID)
}

// ── GetLLMContext: nil templates/context_documents safe ──────────────────────

// TC LC-02: When no prefs row exists the defaults (nil slices) are returned safely
func TestGetLLMContext_DefaultsWhenNoPrefsRow(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive,
			DisplayName: "Bob", Locale: "en-GB", Timezone: "UTC",
			Credentials: map[string]string{}},
	}}
	svc := newSvc(repo) // FakePreferencesRepo returns zero-value prefs when not seeded

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, lc.UserID)
	assert.Equal(t, "Bob", lc.DisplayName)
	// Service must not panic or return nil — empty slices are acceptable
	assert.NotNil(t, lc)
}

// Deleted survives the cache round trip: the second call is served from the
// projection key and must still report deleted=true.
func TestGetLLMContext_DeletedFlag_SurvivesCache(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, DisplayName: "Deleted user",
			Status: domain.UserStatusDeleted, Credentials: map[string]string{}},
	}}
	svc := newSvc(repo)

	first, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	require.True(t, first.Deleted)

	repo.users = map[uuid.UUID]*domain.User{} // force a cache hit on the next call
	second, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.True(t, second.Deleted, "cached projection must keep the deleted flag")
}

// A projection cached before the flag existed has no Deleted key and must
// decode as false (not an error, not a cache eviction).
func TestGetLLMContext_LegacyCacheEntry_DeletedDefaultsFalse(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	legacy := []byte(`{"UserID":"` + userID.String() + `","DisplayName":"Alice","Templates":[],"ContextDocuments":[],"Credentials":{}}`)
	require.NoError(t, cache.Fill(context.Background(), cache.LLMContextKey(tenantID, userID), legacy, time.Minute))
	svc := service.NewLLMContextService(&fakeUserRepo{users: map[uuid.UUID]*domain.User{}},
		fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", lc.DisplayName)
	assert.False(t, lc.Deleted)
}

// TC LC-05: Soft-deleted user is not found (fake repo simulates the real DB behaviour)
func TestGetLLMContext_SoftDeletedUser_NotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	// Simulate the real DB behaviour: FindByID filters WHERE status != 'deleted',
	// so a deleted user is indistinguishable from a non-existent user.
	svc := newSvc(&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)})

	_, err := svc.GetLLMContext(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// TC: locale and timezone are included in the LLM context response
func TestGetLLMContext_LocaleAndTimezoneIncluded(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {
			ID: userID, TenantID: tenantID, Status: domain.UserStatusActive,
			Credentials: map[string]string{},
			Timezone:    "Asia/Kolkata", Locale: "hi-IN",
		},
	}}
	svc := newSvc(repo)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "Asia/Kolkata", lc.Timezone)
	assert.Equal(t, "hi-IN", lc.Locale)
}

// ── GetLLMContext: corrupt cache bytes + eviction error ───────────────────────

func TestGetLLMContext_CorruptCacheBytes_EvictionError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewFailingOnDeleteMockCache(errors.New("delete failed"))
	_ = cache.Set(context.Background(), cache.LLMContextKey(tenantID, userID), []byte("not-valid-json"), time.Minute)
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {ID: userID, TenantID: tenantID, Status: domain.UserStatusActive, Credentials: map[string]string{}},
	}}
	svc := service.NewLLMContextService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, lc.UserID)
}

// TestGetLLMContext_NilCredentials_SerializesToEmptyObject verifies that when a
// user has never set any credentials (Credentials == nil in the DB row), the
// LLM context response serialises the field as {} not null. Downstream LLM
// services expect a JSON object and may panic on a null.
func TestGetLLMContext_NilCredentials_SerializesToEmptyObject(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &fakeUserRepo{users: map[uuid.UUID]*domain.User{
		userID: {
			ID: userID, TenantID: tenantID, Status: domain.UserStatusActive,
			Credentials: nil, // explicitly nil — user has never set any credentials
		},
	}}
	svc := newSvc(repo)

	lc, err := svc.GetLLMContext(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.NotNil(t, lc.Credentials, "Credentials must be an empty map, not nil")
	assert.Empty(t, lc.Credentials, "Credentials must be empty when unset")

	// Verify JSON serialisation uses {} not null — LLMContext has no json tags
	// so the field name is the Go struct field name ("Credentials").
	// This matters for the cache round-trip: a nil map serialises as null and
	// deserialises back as nil, losing the distinction with "not set".
	raw, err := json.Marshal(lc)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	creds, ok := m["Credentials"] // capital C: no json tag on domain.LLMContext
	require.True(t, ok, "Credentials key must be present in marshalled JSON")
	assert.IsType(t, map[string]any{}, creds, "Credentials must serialise as a JSON object {}, not null")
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

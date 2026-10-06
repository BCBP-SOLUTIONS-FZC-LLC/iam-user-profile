package user_service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

// encodeUserForCache mirrors the (unexported) cachedUserProfile envelope in
// internal/core/service/helpers.go so tests can pre-populate the cache for
// hit-vs-miss ordering scenarios.
func encodeUserForCache(u *domain.User) ([]byte, error) {
	return json.Marshal(struct {
		User  *domain.User         `json:"user"`
		Avail *domain.Availability `json:"avail,omitempty"`
	}{User: u})
}

// ── fakes ─────────────────────────────────────────────────────────────────────

type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	u, ok := r.users[userID]
	if !ok {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return u, nil
}

func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	var out []*domain.User
	for _, id := range ids {
		if u, ok := r.users[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) Update(_ context.Context, u *domain.User, expectedVersion *int64) error {
	existing, ok := r.users[u.ID]
	if !ok {
		return domain.NewError(domain.ErrUserNotFound, "not found")
	}
	if expectedVersion != nil && existing.RecordVersion != *expectedVersion {
		return domain.NewError(domain.ErrVersionConflict, "version mismatch")
	}
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *fakeUserRepo) SoftDelete(_ context.Context, _, userID uuid.UUID) error {
	u, ok := r.users[userID]
	if !ok {
		return domain.NewError(domain.ErrUserNotFound, "not found")
	}
	u.Status = domain.UserStatusDeleted
	return nil
}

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

func newSvc(repo *fakeUserRepo) *service.UserService {
	return service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), &fixtures.FakeTxRunner{})
}

// ── GetUser ───────────────────────────────────────────────────────────────────

func TestGetUser_CacheHit(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	ctx := context.Background()
	u1, _, err := svc.GetUser(ctx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, u1.ID)

	// Remove from repo — second call must come from cache.
	delete(repo.users, userID)
	u2, _, err := svc.GetUser(ctx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, u1.ID, u2.ID)
}

func TestGetUser_NotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())
	_, _, err := svc.GetUser(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── BatchGetUsers ─────────────────────────────────────────────────────────────

func TestBatchGetUsers_AllFromDB(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	repo := newFakeUserRepo()
	for _, id := range ids {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	svc := newSvc(repo)
	users, err := svc.BatchGetUsers(context.Background(), tenantID, ids)
	require.NoError(t, err)
	assert.Len(t, users, 3)
}

func TestBatchGetUsers_AllFromCache(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	repo := newFakeUserRepo()
	for _, id := range ids {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	svc := newSvc(repo)
	ctx := context.Background()

	// Warm cache
	_, err := svc.BatchGetUsers(ctx, tenantID, ids)
	require.NoError(t, err)

	// Clear repo — must hit cache only
	for _, id := range ids {
		delete(repo.users, id)
	}
	users, err := svc.BatchGetUsers(ctx, tenantID, ids)
	require.NoError(t, err)
	assert.Len(t, users, 2)
}

func TestBatchGetUsers_PartialCacheMiss(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	id1, id2, id3 := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	for _, id := range []uuid.UUID{id1, id2, id3} {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	svc := newSvc(repo)
	ctx := context.Background()

	// Warm cache for id1 only
	_, _, _ = svc.GetUser(ctx, tenantID, id1)

	// Remove id1 from repo — batch must get id1 from cache, id2/id3 from DB
	delete(repo.users, id1)
	users, err := svc.BatchGetUsers(ctx, tenantID, []uuid.UUID{id1, id2, id3})
	require.NoError(t, err)
	assert.Len(t, users, 3)
}

func TestBatchGetUsers_PreservesRequestOrder(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	repo := newFakeUserRepo()
	for _, id := range ids {
		repo.users[id] = fixtures.NewUser(tenantID, id)
	}
	svc := newSvc(repo)
	users, err := svc.BatchGetUsers(context.Background(), tenantID, ids)
	require.NoError(t, err)
	require.Len(t, users, 3)
	for i, u := range users {
		assert.Equal(t, ids[i], u.ID, "order must match request")
	}
}

// TestBatchGetUsers_PreservesOrder_MixedCacheHitsAndMisses covers LLD §8.8.2
// hot-path: the batch response must preserve request order even when SOME IDs
// are cache hits (served via MGET) and OTHERS are DB misses (fetched via
// FindManyByIDs and back-filled). The two paths converge in a single results
// map, so a naive iteration would return DB-hit order, not request order.
func TestBatchGetUsers_PreservesOrder_MixedCacheHitsAndMisses(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	cachedID := uuid.New() // will be pre-populated in cache
	dbID := uuid.New()     // will be fetched from DB
	// Request order: DB-miss first, cache-hit second — force the merge
	// step to interleave results, not blindly append DB rows.
	ids := []uuid.UUID{dbID, cachedID}

	repo := newFakeUserRepo()
	repo.users[cachedID] = fixtures.NewUser(tenantID, cachedID)
	repo.users[dbID] = fixtures.NewUser(tenantID, dbID)

	cache := fixtures.NewMockCache()
	// Pre-populate cache for cachedID only — dbID must miss and be fetched from repo.
	encoded, err := encodeUserForCache(repo.users[cachedID])
	require.NoError(t, err)
	require.NoError(t, cache.Set(context.Background(), cache.UserKey(tenantID, cachedID), encoded, time.Minute))

	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})
	users, err := svc.BatchGetUsers(context.Background(), tenantID, ids)
	require.NoError(t, err)
	require.Len(t, users, 2)
	assert.Equal(t, dbID, users[0].ID, "position 0 must be the DB-miss ID from the request order")
	assert.Equal(t, cachedID, users[1].ID, "position 1 must be the cache-hit ID from the request order")
}

// ── UpdateUser ────────────────────────────────────────────────────────────────

func TestUpdateUser_DisplayName(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("New Name"),
	})
	require.NoError(t, err)
	assert.Equal(t, "New Name", u.DisplayName)
}

func TestUpdateUser_VersionConflict(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 5
	repo.users[userID] = u
	svc := newSvc(repo)

	wrongVersion := int64(3)
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName:     ptr("New"),
		ExpectedVersion: &wrongVersion,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrVersionConflict))
}

func TestUpdateUser_LastWriterWins_NoVersion(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 99
	repo.users[userID] = u
	svc := newSvc(repo)

	// No ExpectedVersion → succeeds regardless of current version
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("Overwrite"),
	})
	require.NoError(t, err)
}

func TestUpdateUser_InvalidTimezone(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Timezone: ptr("Mars/Olympus"),
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidTimezone))
}

func TestUpdateUser_ValidTimezone(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Timezone: ptr("America/New_York"),
	})
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", u.Timezone)
}

func TestUpdateUser_InvalidLocale(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Locale: ptr("not valid locale!@#"),
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidLocale))
}

func TestUpdateUser_ValidLocale(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Locale: ptr("ar-AE"),
	})
	require.NoError(t, err)
	assert.Equal(t, "ar-AE", u.Locale)
}

func TestUpdateUser_NoChanges_ReturnsCurrentUser(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	original := fixtures.NewUser(tenantID, userID)
	repo.users[userID] = original
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{})
	require.NoError(t, err)
	assert.Equal(t, original.DisplayName, u.DisplayName)
}

func TestUpdateUser_AllOptionalFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	b := true
	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName:           ptr("New Name"),
		DisplayNameOverridden: &b,
		JobTitle:              ptr("New Title"),
		JobTitleOverridden:    &b,
		Phone:                 ptr("+971501234567"),
		Credentials:           map[string]string{"saml_attr": "value"},
	})
	require.NoError(t, err)
	assert.Equal(t, "New Name", u.DisplayName)
	assert.True(t, u.DisplayNameOverridden)
	assert.Equal(t, "New Title", u.JobTitle)
}

func TestUpdateUser_UserNotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())
	_, err := svc.UpdateUser(context.Background(), tenantID, uuid.New(), service.UpdateUserInput{
		DisplayName: ptr("X"),
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── EnsureSelfProvisioned ─────────────────────────────────────────────────────

func TestEnsureSelfProvisioned_CreatesProvisionalRow(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())
	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}

	u, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.True(t, u.Provisional)
	assert.Equal(t, domain.UserStatusActive, u.Status)
}

func TestEnsureSelfProvisioned_PublishesUserProvisionedEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
	)
	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}

	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1, "expected exactly one UserProvisioned event")
	assert.Equal(t, domain.EventUserProvisioned, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

func TestEnsureSelfProvisioned_ReturnsExistingUser(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	existing := fixtures.NewUser(tenantID, userID)
	existing.Provisional = false
	repo.users[userID] = existing
	svc := newSvc(repo)

	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}
	u, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.NoError(t, err)
	assert.False(t, u.Provisional, "existing non-provisional user must be returned as-is")
}

func ptr[T any](v T) *T { return &v }

// ── UpdateUser: job_title, phone, multi-field updates ────────────────────────

// TC P-26: Update job_title
func TestUpdateUser_JobTitle(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		JobTitle: ptr("Senior Engineer"),
	})
	require.NoError(t, err)
	assert.Equal(t, "Senior Engineer", u.JobTitle)
}

// TC P-04, P-28: Update phone (valid E.164), and remove phone by empty string
func TestUpdateUser_Phone_SetAndClear(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Phone: ptr("+971501234567"),
	})
	require.NoError(t, err)
	assert.Equal(t, "+971501234567", u.Phone)

	u, err = svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Phone: ptr(""),
	})
	require.NoError(t, err)
	assert.Equal(t, "", u.Phone, "empty string clears the phone field")
}

// TC P-07, P-30: Add credentials and merge with existing
func TestUpdateUser_Credentials_AddAndMerge(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = map[string]string{"existing": "value"}
	repo.users[userID] = u
	svc := newSvc(repo)

	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Credentials: map[string]string{"new_key": "new_value"},
	})
	require.NoError(t, err)
	assert.Equal(t, "value", updated.Credentials["existing"], "existing key must be preserved")
	assert.Equal(t, "new_value", updated.Credentials["new_key"], "new key must be added")
}

// TC P-08, P-31: Delete credentials including non-existent key (no-op)
func TestUpdateUser_DeleteCredentials(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = map[string]string{"keep": "a", "remove": "b"}
	repo.users[userID] = u
	svc := newSvc(repo)

	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DeleteCredentials: []string{"remove", "does_not_exist"},
	})
	require.NoError(t, err)
	assert.Equal(t, "a", updated.Credentials["keep"], "non-deleted key must remain")
	_, hasRemoved := updated.Credentials["remove"]
	assert.False(t, hasRemoved, "deleted key must be gone")
}

// TC P-29: Update multiple fields simultaneously
func TestUpdateUser_MultipleFields_AtOnce(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("Multi-Updated Name"),
		JobTitle:    ptr("Multi Title"),
		Phone:       ptr("+441234567890"),
		Timezone:    ptr("Europe/London"),
		Locale:      ptr("en-GB"),
	})
	require.NoError(t, err)
	assert.Equal(t, "Multi-Updated Name", u.DisplayName)
	assert.Equal(t, "Multi Title", u.JobTitle)
	assert.Equal(t, "+441234567890", u.Phone)
	assert.Equal(t, "Europe/London", u.Timezone)
	assert.Equal(t, "en-GB", u.Locale)
}

// TC P-06, P-27: Set display_name_overridden and job_title_overridden flags
func TestUpdateUser_OverrideFlags(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Source = domain.UserSourceFederated
	repo.users[userID] = u
	svc := newSvc(repo)

	trueVal := true
	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName:           ptr("My Override"),
		DisplayNameOverridden: &trueVal,
		JobTitle:              ptr("My Title"),
		JobTitleOverridden:    &trueVal,
	})
	require.NoError(t, err)
	assert.Equal(t, "My Override", updated.DisplayName)
	assert.True(t, updated.DisplayNameOverridden, "display_name_overridden must be set to true")
	assert.True(t, updated.JobTitleOverridden, "job_title_overridden must be set to true")
}

// TC TC-NEW-02: After override flag reset to false, subsequent PatchIdentity CAN overwrite
func TestUpdateUser_ResetOverrideFlagToFalse(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "Original Override"
	u.DisplayNameOverridden = true
	repo.users[userID] = u
	svc := newSvc(repo)

	falseVal := false
	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayNameOverridden: &falseVal,
	})
	require.NoError(t, err)
	assert.False(t, updated.DisplayNameOverridden, "override flag must be reset to false")
}

// TC P-09: Update with correct expected_version succeeds
func TestUpdateUser_CorrectExpectedVersion_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 3
	repo.users[userID] = u
	svc := newSvc(repo)

	correctVersion := int64(3)
	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName:     ptr("New Name"),
		ExpectedVersion: &correctVersion,
	})
	require.NoError(t, err)
	assert.Equal(t, "New Name", updated.DisplayName)
}

// TC P-25: display_name exactly 255 characters (boundary — must pass at service layer)
func TestUpdateUser_DisplayName_Exactly255Chars(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	name255 := strings.Repeat("A", 255)
	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr(name255),
	})
	require.NoError(t, err)
	assert.Equal(t, name255, u.DisplayName)
}

// TC: UpdateUser publishes UserUpdated event with changed_fields
func TestUpdateUser_PublishesUserUpdatedEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("Event Test Name"),
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1, "exactly one UserUpdated event must be published")
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

// UpdateUser with no changes must not publish any event (skip write)
func TestUpdateUser_NoChanges_NoEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{})
	require.NoError(t, err)
	assert.Empty(t, pub.Events(), "no event must be published when nothing changes")
}

// ── BatchGetUsers: additional edge cases ─────────────────────────────────────

// TC: unknown IDs are simply absent from the result (not an error)
func TestBatchGetUsers_UnknownIDs_AbsentFromResult(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	knownID := uuid.New()
	unknownID := uuid.New()
	repo := newFakeUserRepo()
	repo.users[knownID] = fixtures.NewUser(tenantID, knownID)
	svc := newSvc(repo)

	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{knownID, unknownID})
	require.NoError(t, err)
	assert.Len(t, users, 1, "unknown ID must be absent, not an error")
	assert.Equal(t, knownID, users[0].ID)
}

// TC: empty IDs slice returns empty result, no error
func TestBatchGetUsers_EmptyIDs_ReturnsEmpty(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{})
	require.NoError(t, err)
	assert.Empty(t, users)
}

// ── BatchGetUsers: exceeds max ID limit ───────────────────────────────────────

func TestBatchGetUsers_ExceedsMaxIDs_Error(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	ids := make([]uuid.UUID, 201) // > batchGetMaxIDs (200)
	for i := range ids {
		ids[i] = uuid.New()
	}
	svc := newSvc(newFakeUserRepo())

	_, err := svc.BatchGetUsers(context.Background(), tenantID, ids)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum")
}

// ── BatchGetUsers: soft-deleted user returned with status=deleted (TC-NEW-05) ─

// LLD §5.4 #2: "Soft-deleted users are returned, not omitted: a status='deleted'
// row comes back with its scrubbed fields and status:'deleted'."
func TestBatchGetUsers_SoftDeletedUserReturnedWithDeletedStatus(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	activeID := uuid.New()
	deletedID := uuid.New()

	repo := newFakeUserRepo()
	repo.users[activeID] = fixtures.NewUser(tenantID, activeID)
	deletedUser := fixtures.NewUser(tenantID, deletedID)
	deletedUser.Status = domain.UserStatusDeleted
	deletedUser.DisplayName = "Deleted user"
	deletedUser.Email = fixtures.StrPtr("deleted+" + deletedID.String() + "@invalid")
	repo.users[deletedID] = deletedUser

	svc := newSvc(repo)
	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{activeID, deletedID})
	require.NoError(t, err)
	require.Len(t, users, 2)

	byID := make(map[uuid.UUID]*domain.User, 2)
	for _, u := range users {
		byID[u.ID] = u
	}
	assert.Equal(t, domain.UserStatusActive, byID[activeID].Status)
	assert.Equal(t, domain.UserStatusDeleted, byID[deletedID].Status, "soft-deleted user must appear in batch result")
	assert.Equal(t, "Deleted user", byID[deletedID].DisplayName, "display_name must be scrubbed sentinel")
}

// ── UpdateUser: cache.Delete failure is non-fatal ─────────────────────────────

func TestUpdateUser_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	u, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("New Name"),
	})
	require.NoError(t, err)
	assert.Equal(t, "New Name", u.DisplayName)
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

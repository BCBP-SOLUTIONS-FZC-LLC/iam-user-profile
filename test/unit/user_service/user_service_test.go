package user_service_test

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

// ── fakes ─────────────────────────────────────────────────────────────────────

type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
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

func newSvc(repo *fakeUserRepo) *service.UserService {
	return service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), &fixtures.FakeTxRunner{})
}

// ── GetUser ───────────────────────────────────────────────────────────────────

func TestGetUser_CacheHit(t *testing.T) {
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
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())
	_, _, err := svc.GetUser(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── BatchGetUsers ─────────────────────────────────────────────────────────────

func TestBatchGetUsers_AllFromDB(t *testing.T) {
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

// ── UpdateUser ────────────────────────────────────────────────────────────────

func TestUpdateUser_DisplayName(t *testing.T) {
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
	tenantID, userID := uuid.New(), uuid.New()

	pub := fixtures.NewMockContextEventPublisher()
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
	require.Len(t, events, 1, "expected exactly one user.provisioned event")
	assert.Equal(t, domain.EventUserProvisioned, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

func TestEnsureSelfProvisioned_ReturnsExistingUser(t *testing.T) {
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

// ── BatchGetUsers: exceeds max ID limit ───────────────────────────────────────

func TestBatchGetUsers_ExceedsMaxIDs_Error(t *testing.T) {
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

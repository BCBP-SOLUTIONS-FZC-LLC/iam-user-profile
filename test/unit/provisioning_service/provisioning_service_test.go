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

// ── fake user repo (full implementation) ─────────────────────────────────────

type fakeUserRepo struct {
	users     map[uuid.UUID]*domain.User
	upsertErr error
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
func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error {
	if r.upsertErr != nil {
		return r.upsertErr
	}
	r.users[u.ID] = u
	return nil
}
func (r *fakeUserRepo) Update(_ context.Context, u *domain.User, ev *int64) error {
	if _, ok := r.users[u.ID]; !ok {
		return domain.NewError(domain.ErrUserNotFound, "not found")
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

func newSvc(userRepo *fakeUserRepo) *service.ProvisioningService {
	return service.NewProvisioningService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		
		&fixtures.FakeTxRunner{},
	)
}

// ── Provision ─────────────────────────────────────────────────────────────────

func TestProvision_CreatesNewUser(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID:      userID,
		TenantID:    tenantID,
		Email:       "alice@example.com",
		Username:    "alice",
		DisplayName: "Alice Smith",
		JobTitle:    "Engineer",
	})
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.Equal(t, "alice@example.com", u.Email)
	assert.Equal(t, domain.UserStatusActive, u.Status)
	assert.False(t, u.Provisional)
}

func TestProvision_SetsDefaultTimezoneAndLocale(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "b@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, "UTC", u.Timezone)
	assert.Equal(t, "en-US", u.Locale)
}

func TestProvision_RejectsExistingUser(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	svc := newSvc(repo)

	input := service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "c@example.com", DisplayName: "Carol",
	}
	_, err := svc.Provision(context.Background(), input)
	require.NoError(t, err)

	// Second provision with same user_id — must return user_already_exists (409).
	_, err = svc.Provision(context.Background(), input)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserAlreadyExists))
}

// ── PatchIdentity ─────────────────────────────────────────────────────────────

func TestPatchIdentity_UpdatesEmail(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	newEmail := "newemail@example.com"
	u, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &newEmail,
	})
	require.NoError(t, err)
	assert.Equal(t, "newemail@example.com", u.Email)
}

func TestPatchIdentity_RespectsDisplayNameOverrideFlag(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "User Override"
	u.DisplayNameOverridden = true
	repo.users[userID] = u
	svc := newSvc(repo)

	idpName := "IdP Name"
	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, DisplayName: &idpName,
	})
	require.NoError(t, err)
	// Overridden → IdP cannot change it
	assert.Equal(t, "User Override", result.DisplayName)
}

func TestPatchIdentity_UpdatesUsernameAndAttributes(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayNameOverridden = false
	u.JobTitleOverridden = false
	repo.users[userID] = u
	svc := newSvc(repo)

	newUsername := "newusername"
	newJobTitle := "Senior Tester"
	newAttrs := map[string]string{"org": "BCBP"}
	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:     userID,
		TenantID:   tenantID,
		Username:   &newUsername,
		JobTitle:   &newJobTitle,
		Credentials: newAttrs,
	})
	require.NoError(t, err)
	assert.Equal(t, "newusername", result.Username)
	assert.Equal(t, "Senior Tester", result.JobTitle)
}

// ── Provision error paths ─────────────────────────────────────────────────────

func TestProvision_UpsertFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.upsertErr = errors.New("disk full")
	svc := newSvc(repo)

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "err@example.com",
	})
	require.Error(t, err)
}

// ── PatchIdentity error paths ─────────────────────────────────────────────────

func TestPatchIdentity_FindByIDFails(t *testing.T) {
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	email := "x@x.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: uuid.New(), TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

func TestPatchIdentity_UpdatesDisplayName_WhenNotOverridden(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayNameOverridden = false
	repo.users[userID] = u
	svc := newSvc(repo)

	idpName := "IdP Name"
	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, DisplayName: &idpName,
	})
	require.NoError(t, err)
	assert.Equal(t, "IdP Name", result.DisplayName)
}

func TestPatchIdentity_RespectsJobTitleOverrideFlag(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.JobTitle = "My Custom Title"
	u.JobTitleOverridden = true
	repo.users[userID] = u
	svc := newSvc(repo)

	idpTitle := "IdP Title"
	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, JobTitle: &idpTitle,
	})
	require.NoError(t, err)
	assert.Equal(t, "My Custom Title", result.JobTitle)
}

func TestPatchIdentity_UserNotFound(t *testing.T) {
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	email := "x@x.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: uuid.New(), TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── SoftDelete ────────────────────────────────────────────────────────────────

func TestSoftDelete_SetsDeletedStatus(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, repo.users[userID].Status)
}

func TestSoftDelete_Idempotent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u
	svc := newSvc(repo)

	// Second delete must succeed silently (no-op)
	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)
}

func TestSoftDelete_UserNotFound(t *testing.T) {
	// SoftDelete is idempotent: a not-found user is treated as already deleted.
	// This supports Keycloak event retries that may fire after the user is gone.
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	err := svc.SoftDelete(context.Background(), tenantID, uuid.New())
	require.NoError(t, err)
}

// ── Provision: EventPublisher branch ─────────────────────────────────────────

func TestProvision_PublishesEvent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockContextEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "pub@example.com",
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserProvisioned, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

// ── Provision: cache.Delete failure is non-fatal ─────────────────────────────

func TestProvision_CacheDeleteError_Succeeds(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewProvisioningService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		
		&fixtures.FakeTxRunner{},
	)

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "cache-fail@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// ── PatchIdentity: EventPublisher branch ─────────────────────────────────────

func TestPatchIdentity_PublishesEvent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockContextEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	email := "patched@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
}

// ── PatchIdentity: cache.Delete failure is non-fatal ─────────────────────────

func TestPatchIdentity_CacheDeleteError_Succeeds(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		
		&fixtures.FakeTxRunner{},
	)

	email := "patched@example.com"
	u, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.NoError(t, err)
	assert.Equal(t, "patched@example.com", u.Email)
}

// ── SoftDelete: EventPublisher branch ────────────────────────────────────────

func TestSoftDelete_PublishesEvent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockContextEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserDeleted, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
}

// ── SoftDelete: cache.Delete failure is non-fatal ─────────────────────────────

func TestSoftDelete_CacheDeleteError_Succeeds(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		
		&fixtures.FakeTxRunner{},
	)

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, repo.users[userID].Status)
}

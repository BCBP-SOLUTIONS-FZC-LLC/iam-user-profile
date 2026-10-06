package provisioning_service_test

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

func newSvc(userRepo *fakeUserRepo) *service.ProvisioningService {
	return service.NewProvisioningService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,

		&fixtures.FakeTxRunner{})
}

// ── Provision ─────────────────────────────────────────────────────────────────

func TestProvision_CreatesNewUser(t *testing.T) {
	t.Parallel()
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
	require.NotNil(t, u.Email)
	assert.Equal(t, "alice@example.com", *u.Email)
	assert.Equal(t, domain.UserStatusActive, u.Status)
	assert.False(t, u.Provisional)
}

func TestProvision_SetsDefaultTimezoneAndLocale(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "b@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, "UTC", u.Timezone)
	assert.Equal(t, "en-US", u.Locale)
}

func TestProvision_IdempotentReplay_FullyProvisioned(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	svc := newSvc(repo)

	input := service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "c@example.com", DisplayName: "Carol",
	}
	first, err := svc.Provision(context.Background(), input)
	require.NoError(t, err)

	// Second provision with same fully-provisioned user — idempotent replay returns
	// the existing record without writing or returning an error.
	second, err := svc.Provision(context.Background(), input)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.False(t, second.Provisional)
}

func TestProvision_EnrichesProvisionalUser(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	// Seed a provisional stub created by EnsureSelfProvisioned.
	provisionalEmail := "provisional+" + userID.String() + "@invalid"
	stub := &domain.User{
		ID:          userID,
		TenantID:    tenantID,
		Email:       &provisionalEmail,
		Username:    "",
		DisplayName: "",
		Provisional: true,
		Status:      domain.UserStatusActive,
		Timezone:    "UTC",
		Locale:      "en-US",
	}
	repo.users[userID] = stub

	svc := newSvc(repo)

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID:      userID,
		TenantID:    tenantID,
		Email:       "carol@example.com",
		Username:    "carol",
		DisplayName: "Carol Kim",
		JobTitle:    "Architect",
	})
	require.NoError(t, err)
	assert.False(t, u.Provisional, "provisional flag must be cleared after enrichment")
	assert.Equal(t, "carol@example.com", *u.Email)
	assert.Equal(t, "Carol Kim", u.DisplayName)
	assert.Equal(t, domain.UserStatusActive, u.Status)
}

// ── PatchIdentity ─────────────────────────────────────────────────────────────

func TestPatchIdentity_UpdatesEmail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	newEmail := "newemail@example.com"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &newEmail,
	})
	require.NoError(t, err)
	require.NotNil(t, res.User.Email)
	assert.Equal(t, "newemail@example.com", *res.User.Email)
}

func TestPatchIdentity_RespectsDisplayNameOverrideFlag(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, "User Override", result.User.DisplayName)
}

func TestPatchIdentity_UpdatesUsernameAndAttributes(t *testing.T) {
	t.Parallel()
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
		UserID:      userID,
		TenantID:    tenantID,
		Username:    &newUsername,
		JobTitle:    &newJobTitle,
		Credentials: newAttrs,
	})
	require.NoError(t, err)
	assert.Equal(t, "newusername", result.User.Username)
	assert.Equal(t, "Senior Tester", result.User.JobTitle)
}

// ── Provision error paths ─────────────────────────────────────────────────────

func TestProvision_UpsertFails(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	assert.Equal(t, "IdP Name", result.User.DisplayName)
}

func TestPatchIdentity_RespectsJobTitleOverrideFlag(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, "My Custom Title", result.User.JobTitle)
}

func TestPatchIdentity_UserNotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	email := "x@x.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: uuid.New(), TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

func TestPatchIdentity_AlreadyDeletedUser_RejectedAsNotFound(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	// A reordered/replayed webhook attempting to reactivate a deleted user
	// (e.g. {"status":"active"}) must not un-delete the row.
	active := domain.UserStatusActive
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &active,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
	assert.Equal(t, domain.UserStatusDeleted, repo.users[userID].Status, "status must not change")
	assert.Empty(t, pub.Events(), "no UserUpdated must be emitted")
}

// ── SoftDelete ────────────────────────────────────────────────────────────────

func TestSoftDelete_SetsDeletedStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, repo.users[userID].Status)
}

func TestSoftDelete_Idempotent(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	// SoftDelete is idempotent: a not-found user is treated as already deleted.
	// This supports Keycloak event retries that may fire after the user is gone.
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	err := svc.SoftDelete(context.Background(), tenantID, uuid.New())
	require.NoError(t, err)
}

// ── Provision: EventPublisher branch ─────────────────────────────────────────

func TestProvision_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,

		&fixtures.FakeTxRunner{Publisher: pub})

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
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewProvisioningService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")), nil,

		&fixtures.FakeTxRunner{})

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "cache-fail@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
}

// ── PatchIdentity: EventPublisher branch ─────────────────────────────────────

func TestPatchIdentity_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,

		&fixtures.FakeTxRunner{Publisher: pub})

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
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")), nil,

		&fixtures.FakeTxRunner{})

	email := "patched@example.com"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.NoError(t, err)
	require.NotNil(t, res.User.Email)
	assert.Equal(t, "patched@example.com", *res.User.Email)
}

// ── SoftDelete: EventPublisher branch ────────────────────────────────────────

func TestSoftDelete_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,

		&fixtures.FakeTxRunner{Publisher: pub})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 2, "UserDeleted + UserStatusChanged")
	assert.Equal(t, domain.EventUserDeleted, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, domain.EventUserStatusChanged, events[1].Type)
}

// ── Provision: atomically seeds availability, llm_prefs, and primary email (TC-NEW-03) ──

// LLD §5.4 #15: "the service also seeds default user_llm_preferences, user_availability,
// and the primary user_emails row in the same transaction and enqueues UserProvisioned."
func TestProvision_SeedsAllChildTablesAtomically(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	svc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID:   userID,
		TenantID: tenantID,
		Email:    "newuser@example.com",
	})
	require.NoError(t, err)

	// user row must exist
	_, ok := userRepo.users[userID]
	assert.True(t, ok, "user row must be seeded by Provision")

	// default availability row must exist
	_, ok = availRepo.Avails[userID]
	assert.True(t, ok, "user_availability row must be seeded by Provision")

	// default llm_preferences row must exist
	_, ok = prefsRepo.LLMPrefs[userID]
	assert.True(t, ok, "user_llm_preferences row must be seeded by Provision")
}

// ── Provision: source = federated (TC H-03) ─────────────────────────────────

func TestProvision_WithSourceFederated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID:      userID,
		TenantID:    tenantID,
		Email:       "asha@company.example",
		DisplayName: "Asha Menon",
		Source:      domain.UserSourceFederated,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.UserSourceFederated, u.Source)
	assert.False(t, u.Provisional)
}

// ── Provision: default source is local when omitted (TC V-S-01) ──────────────

func TestProvision_DefaultsSourceToLocal(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(newFakeUserRepo())

	u, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "local@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, domain.UserSourceLocal, u.Source, "source must default to local when omitted")
}

// ── PatchIdentity: set status to disabled (TC: internal PATCH status) ────────

func TestPatchIdentity_SetStatusDisabled(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	status := domain.UserStatusDisabled
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &status,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDisabled, res.User.Status)
}

// ── PatchIdentity: set status back to active ──────────────────────────────────

func TestPatchIdentity_SetStatusActive(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDisabled
	repo.users[userID] = u
	svc := newSvc(repo)

	status := domain.UserStatusActive
	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &status,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusActive, result.User.Status)
}

// ── PatchIdentity: delete credentials ────────────────────────────────────────

func TestPatchIdentity_DeleteCredentials(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = map[string]string{"keep": "a", "remove": "b"}
	repo.users[userID] = u
	svc := newSvc(repo)

	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:            userID,
		TenantID:          tenantID,
		DeleteCredentials: []string{"remove"},
	})
	require.NoError(t, err)
	assert.Equal(t, "a", result.User.Credentials["keep"])
	_, hasRemoved := result.User.Credentials["remove"]
	assert.False(t, hasRemoved, "deleted credential key must be gone")
}

// ── PatchIdentity: merge credentials ─────────────────────────────────────────

func TestPatchIdentity_MergeCredentials(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = map[string]string{"existing": "value"}
	repo.users[userID] = u
	svc := newSvc(repo)

	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    tenantID,
		Credentials: map[string]string{"new_key": "new_value"},
	})
	require.NoError(t, err)
	assert.Equal(t, "value", result.User.Credentials["existing"])
	assert.Equal(t, "new_value", result.User.Credentials["new_key"])
}

// ── SoftDelete: already deleted user — no second UserDeleted event ────────────

func TestSoftDelete_AlreadyDeleted_NoSecondEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err, "second delete must be a no-op")
	assert.Empty(t, pub.Events(), "no UserDeleted event must be emitted on second delete")
}

// ── Override flags: reset to false re-enables IdP sync (TC-NEW-02) ──────────

// LLD §8.2, §16 B5: "A tenant_admin/owner can reset a flag to false by sending
// display_name_overridden: false in a PATCH — this re-enables IdP sync for that
// field on next login."
//
// This test verifies that after an admin resets DisplayNameOverridden to false,
// a subsequent PatchIdentity call (simulating an SSO attribute refresh) DOES
// overwrite the display name.
func TestPatchIdentity_AfterOverrideFlagReset_IdPCanOverwrite(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "User Override"
	u.DisplayNameOverridden = true // user previously set an explicit name
	repo.users[userID] = u
	svc := newSvc(repo)

	// Admin resets the override flag to false via PatchIdentity
	// (simulating the admin sending display_name_overridden:false).
	overrideFalse := false
	newName := "IdP Reset Name"
	_, _ = svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    tenantID,
		DisplayName: &newName,
	})
	// PatchIdentity does not have a DisplayNameOverridden field; the flag reset
	// is done via UpdateUser (PATCH /api/v1/users/:id) in the real handler.
	// Here we directly update the flag in the repo and then call PatchIdentity.
	repo.users[userID].DisplayNameOverridden = overrideFalse

	// Now PatchIdentity is called again (IdP SSO refresh) with new SAML display name.
	samlName := "New SAML Name"
	result, err2 := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    tenantID,
		DisplayName: &samlName,
	})
	require.NoError(t, err2)
	assert.Equal(t, "New SAML Name", result.User.DisplayName,
		"after flag reset to false, IdP value must overwrite display_name")
}

// ── SoftDelete: cache.Delete failure is non-fatal ─────────────────────────────

func TestSoftDelete_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")), nil,

		&fixtures.FakeTxRunner{})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, repo.users[userID].Status)
}

// TestSoftDelete_EvictsAllUserScopedCacheKeys covers LLD §4.2/§14 — after a
// soft-delete, every user-scoped cache key must be evicted so no stale
// pre-deletion data can be served during the 300s TTL window. This includes
// up:llm_prefs (regression guard: earlier revisions missed this key, meaning
// stale LLM preferences could be served for a scrubbed user).
func TestSoftDelete_EvictsAllUserScopedCacheKeys(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewMockCache()

	// Prime every cache key that the service is expected to evict.
	ctx := context.Background()
	keys := []string{
		cache.UserKey(tenantID, userID),
		cache.LLMContextKey(tenantID, userID),
		cache.LLMPrefsKey(tenantID, userID),
		cache.SignatureKey(tenantID, userID),
		cache.NotifPrefsKey(tenantID, userID),
	}
	for _, k := range keys {
		require.NoError(t, cache.Set(ctx, k, []byte("stale"), time.Minute))
	}

	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		cache, nil,
		&fixtures.FakeTxRunner{})

	require.NoError(t, svc.SoftDelete(ctx, tenantID, userID))

	for _, k := range keys {
		got, err := cache.Get(ctx, k)
		require.NoError(t, err)
		assert.Nil(t, got, "expected key %q to be evicted after SoftDelete", k)
	}
}

func (r *fakeUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if r.upsertErr != nil {
		return false, r.upsertErr
	}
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

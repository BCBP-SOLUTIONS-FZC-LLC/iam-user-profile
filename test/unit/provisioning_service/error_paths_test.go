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

// ── PatchIdentity: Update error ───────────────────────────────────────────────

func TestPatchIdentity_UpdateFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update failed")
	repo := &errorOnUpdateUserRepo{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		updateErr: updateErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	email := "new@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── SoftDelete: SoftDelete error ─────────────────────────────────────────────

func TestSoftDelete_SoftDeleteFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	softDeleteErr := errors.New("soft delete failed")
	repo := &errorOnSoftDeleteRepo{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		deleteErr: softDeleteErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, softDeleteErr)
}

// ── Provision: avail.Upsert error ────────────────────────────────────────────

func TestProvision_AvailUpsertFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availErr := errors.New("avail upsert failed")
	availRepo := &errorAvailUpsertRepo{err: availErr}
	svc := service.NewProvisioningService(newFakeUserRepo(), availRepo, fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "a@b.com",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, availErr)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type errorOnUpdateUserRepo struct {
	users     map[uuid.UUID]*domain.User
	updateErr error
}

func (r *errorOnUpdateUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpdateUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpdateUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnUpdateUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.updateErr
}
func (r *errorOnUpdateUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpdateUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *errorOnUpdateUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnUpdateUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnUpdateUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpdateUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnUpdateUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

type errorOnSoftDeleteRepo struct {
	users     map[uuid.UUID]*domain.User
	deleteErr error
}

func (r *errorOnSoftDeleteRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnSoftDeleteRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnSoftDeleteRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnSoftDeleteRepo) Update(_ context.Context, u *domain.User, _ *int64) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnSoftDeleteRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnSoftDeleteRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error {
	return r.deleteErr
}
func (r *errorOnSoftDeleteRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnSoftDeleteRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnSoftDeleteRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnSoftDeleteRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnSoftDeleteRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

type errorAvailUpsertRepo struct {
	err error
}

func (r *errorAvailUpsertRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable}, nil
}
func (r *errorAvailUpsertRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return r.err
}
func (r *errorAvailUpsertRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}
func (r *errorAvailUpsertRepo) ResetExpiredOOOAtomic(_ context.Context, _ func(context.Context, *domain.Availability) error) (int, error) {
	return 0, nil
}
func (r *errorAvailUpsertRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
	return nil, nil
}

// ── Provision: prefs.UpsertLLMPrefs error ─────────────────────────────────────

func TestProvision_PrefsUpsertFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsErr := errors.New("prefs upsert failed")
	prefsRepo := &errorOnUpsertPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: prefsErr}
	svc := service.NewProvisioningService(newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(), prefsRepo,
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "prefs-err@example.com",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, prefsErr)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type errorOnUpsertPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errorOnUpsertPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return r.err
}

// ── Provision: FindByID non-UserNotFound DB error (line 60-62) ───────────────

func TestProvision_FindByIDNonUserNotFoundError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	dbErr := errors.New("connection refused")
	repo := &errorOnFindByIDRepo{err: dbErr}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "err@example.com",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── Provision: UpsertPrimaryEmail error inside transaction (line 93-95) ──────

func TestProvision_UpsertPrimaryEmailFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	emailErr := errors.New("email upsert failed")
	repo := &errorOnUpsertPrimaryEmailRepo{
		users:    make(map[uuid.UUID]*domain.User),
		emailErr: emailErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "email-err@example.com",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, emailErr)
}

// ── PatchIdentity: user with nil Credentials (line 153-155) ──────────────────

func TestPatchIdentity_UserWithNilCredentials_InitializesMap(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Credentials = nil // nil map triggers the initialization branch
	repo.users[userID] = u
	svc := newSvc(repo)

	result, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    tenantID,
		Credentials: map[string]string{"new_key": "new_value"},
	})
	require.NoError(t, err)
	assert.Equal(t, "new_value", result.User.Credentials["new_key"])
}

// ── PatchIdentity: UpsertPrimaryEmail error inside transaction (line 184-186) ─

func TestPatchIdentity_UpsertPrimaryEmailFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	emailErr := errors.New("email upsert failed in patch")
	repo := &errorOnUpsertPrimaryEmailRepo{
		users:    map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		emailErr: emailErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	newEmail := "newemail@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &newEmail,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, emailErr)
}

// ── SoftDelete: FindByID returns non-UserNotFound DB error (line 211) ─────────

func TestSoftDelete_FindByIDNonUserNotFoundError(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	dbErr := errors.New("connection refused")
	repo := &errorOnFindByIDRepo{err: dbErr}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

// Returns the configured error for every FindByID call (simulates a DB connection failure)
type errorOnFindByIDRepo struct {
	err error
}

func (r *errorOnFindByIDRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, r.err
}
func (r *errorOnFindByIDRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnFindByIDRepo) Upsert(_ context.Context, _ *domain.User) error           { return nil }
func (r *errorOnFindByIDRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return nil }
func (r *errorOnFindByIDRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnFindByIDRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *errorOnFindByIDRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnFindByIDRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnFindByIDRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnFindByIDRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnFindByIDRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// Succeeds on Upsert but fails on UpsertPrimaryEmail
type errorOnUpsertPrimaryEmailRepo struct {
	users    map[uuid.UUID]*domain.User
	emailErr error
}

func (r *errorOnUpsertPrimaryEmailRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpsertPrimaryEmailRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpsertPrimaryEmailRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnUpsertPrimaryEmailRepo) Update(_ context.Context, u *domain.User, _ *int64) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnUpsertPrimaryEmailRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return r.emailErr
}
func (r *errorOnUpsertPrimaryEmailRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error {
	return nil
}
func (r *errorOnUpsertPrimaryEmailRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *errorOnUpsertPrimaryEmailRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *errorOnUpsertPrimaryEmailRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *errorOnUpsertPrimaryEmailRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *errorOnUpsertPrimaryEmailRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

func (r *errorOnUpdateUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *errorOnUpdateUserRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

func (r *errorOnSoftDeleteRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *errorOnSoftDeleteRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

func (r *errorOnFindByIDRepo) Insert(_ context.Context, _ *domain.User) (bool, error) {
	return true, nil
}

func (r *errorOnFindByIDRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

func (r *errorOnUpsertPrimaryEmailRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *errorOnUpsertPrimaryEmailRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

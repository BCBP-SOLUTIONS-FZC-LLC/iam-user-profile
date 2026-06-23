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

// ── PatchIdentity: Update error ───────────────────────────────────────────────

func TestPatchIdentity_UpdateFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update failed")
	repo := &errorOnUpdateUserRepo{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		updateErr: updateErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	email := "new@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── SoftDelete: SoftDelete error ─────────────────────────────────────────────

func TestSoftDelete_SoftDeleteFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	softDeleteErr := errors.New("soft delete failed")
	repo := &errorOnSoftDeleteRepo{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		deleteErr: softDeleteErr,
	}
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, softDeleteErr)
}

// ── Provision: avail.Upsert error ────────────────────────────────────────────

func TestProvision_AvailUpsertFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	availErr := errors.New("avail upsert failed")
	availRepo := &errorAvailUpsertRepo{err: availErr}
	svc := service.NewProvisioningService(newFakeUserRepo(), availRepo, fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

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

// ── Provision: prefs.UpsertLLMPrefs error ─────────────────────────────────────

func TestProvision_PrefsUpsertFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	prefsErr := errors.New("prefs upsert failed")
	prefsRepo := &errorOnUpsertPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: prefsErr}
	svc := service.NewProvisioningService(newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(), prefsRepo,
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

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

package user_service_test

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

// ── GetUser: FindByID error after cache miss ──────────────────────────────────

func TestGetUser_DBError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	dbErr := errors.New("network timeout")
	repo := &alwaysErrorRepo{err: dbErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── GetUser: avail error propagated ──────────────────────────────────────────

func TestGetUser_AvailError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	availErr := errors.New("avail db error")
	availRepo := &errorAvailRepo{err: availErr}
	svc := service.NewUserService(repo, availRepo, nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, _, err := svc.GetUser(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, availErr)
}

// ── BatchGetUsers: FindManyByIDs error ────────────────────────────────────────

func TestBatchGetUsers_FindManyError_Propagated(t *testing.T) {
	tenantID := uuid.New()
	dbErr := errors.New("batch query failed")
	repo := &alwaysErrorRepo{err: dbErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{uuid.New()})
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── UpdateUser: RunInTx / Update error ───────────────────────────────────────

func TestUpdateUser_UpdateTxError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update tx failed")
	repo := &errorOnUpdateRepoWithUsers{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		updateErr: updateErr,
	}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("new"),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── ClearSignature: Update error ─────────────────────────────────────────────

func TestClearSignature_UpdateError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	updateErr := errors.New("update failed")
	repo := &errorOnUpdateRepoWithUsers{
		users:     map[uuid.UUID]*domain.User{userID: fixtures.NewUser(tenantID, userID)},
		updateErr: updateErr,
	}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	err := svc.ClearSignature(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, updateErr)
}

// ── EnsureSelfProvisioned: Upsert error ──────────────────────────────────────

func TestEnsureSelfProvisioned_UpsertFails(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	upsertErr := errors.New("upsert failed")
	repo := &errorOnUpsertRepo{err: upsertErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.Error(t, err)
	assert.ErrorIs(t, err, upsertErr)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type errorAvailRepo struct {
	err error
}

func (r *errorAvailRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return nil, r.err
}
func (r *errorAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return nil
}
func (r *errorAvailRepo) ResetExpiredOOO(_ context.Context) (int64, error) { return 0, nil }

type errorOnUpdateRepoWithUsers struct {
	users     map[uuid.UUID]*domain.User
	updateErr error
}

func (r *errorOnUpdateRepoWithUsers) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpdateRepoWithUsers) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpdateRepoWithUsers) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *errorOnUpdateRepoWithUsers) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.updateErr
}
func (r *errorOnUpdateRepoWithUsers) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }

type errorOnUpsertRepo struct {
	err error
}

func (r *errorOnUpsertRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *errorOnUpsertRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *errorOnUpsertRepo) Upsert(_ context.Context, _ *domain.User) error           { return r.err }
func (r *errorOnUpsertRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return nil }
func (r *errorOnUpsertRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error       { return nil }

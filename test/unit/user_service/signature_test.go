package user_service_test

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

// ── GetUserForSignatureUpdate ─────────────────────────────────────────────────

func TestGetUserForSignatureUpdate_Success(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := newSvc(repo)

	u, isNew, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID,
		tenantID.String()+"/"+userID.String(), "sha256abc", "v1", nil)
	require.NoError(t, err)
	assert.True(t, isNew, "no prior signature key → first upload")
	assert.Equal(t, tenantID.String()+"/"+userID.String(), u.SignatureKey)
	assert.Equal(t, "sha256abc", u.SignatureImageHash)
}

func TestGetUserForSignatureUpdate_UserNotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	_, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, uuid.New(), "key", "hash", "v1", nil)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

func TestGetUserForSignatureUpdate_UpdateFails(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &errorOnUpdateRepo{fakeUserRepo: newFakeUserRepo()}
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	_, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID, "key", "hash", "v1", nil)
	require.Error(t, err)
}

// ── ClearSignature ────────────────────────────────────────────────────────────

func TestClearSignature_Success(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "existing-key"
	u.SignatureImageHash = "existing-hash"
	repo.users[userID] = u
	svc := newSvc(repo)

	err := svc.ClearSignature(context.Background(), tenantID, userID)
	require.NoError(t, err)
	// LLD §8.7 K2: signature_key + signature_image_hash are preserved so the
	// reconciler CronJob knows which S3 object to version-erase.
	// signature_erasure_pending is set true; both fields are cleared by
	// ClearSignatureErasurePending on confirmed S3 erasure.
	assert.Equal(t, "existing-key", repo.users[userID].SignatureKey,
		"signature_key must be preserved for the reconciler")
	assert.Equal(t, "existing-hash", repo.users[userID].SignatureImageHash,
		"signature_image_hash must be preserved for the reconciler")
	assert.True(t, repo.users[userID].SignatureErasurePending,
		"signature_erasure_pending must flip true so the reconciler picks it up")
}

func TestClearSignature_UserNotFound(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	svc := newSvc(newFakeUserRepo())

	err := svc.ClearSignature(context.Background(), tenantID, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// ── EnsureSelfProvisioned: non-UserNotFound error ─────────────────────────────

func TestEnsureSelfProvisioned_NonNotFoundError_Propagated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	dbErr := errors.New("connection refused")
	repo := &alwaysErrorRepo{err: dbErr}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{})

	rc := fixtures.NewRC(tenantID, userID)
	_, err := svc.EnsureSelfProvisioned(context.Background(), rc)
	require.Error(t, err)
	assert.ErrorIs(t, err, dbErr)
}

// ── GetUserForSignatureUpdate: EventPublisher branch ─────────────────────────

func TestGetUserForSignatureUpdate_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub})

	_, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID,
		"tenant/user/sig.png", "sha256abc", "v1", nil)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
}

// ── GetUserForSignatureUpdate: cache.Delete failure is non-fatal ──────────────

func TestGetUserForSignatureUpdate_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	u, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID, "key", "hash", "v1", nil)
	require.NoError(t, err)
	assert.Equal(t, "key", u.SignatureKey)
}

// ── ClearSignature: EventPublisher branch ─────────────────────────────────────

func TestClearSignature_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "existing-key"
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub})

	err := svc.ClearSignature(context.Background(), tenantID, userID)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
}

// ── ClearSignature: cache.Delete failure is non-fatal ─────────────────────────

func TestClearSignature_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	// SignatureKey must be non-empty so ClearSignature bypasses the no-op
	// early-return and reaches the cache.Delete branch under test.
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "t/u/sig"
	u.SignatureImageHash = "abc"
	repo.users[userID] = u
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), nil,
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
	)

	err := svc.ClearSignature(context.Background(), tenantID, userID)
	require.NoError(t, err)
}

// ── helper fakes ─────────────────────────────────────────────────────────────

type errorOnUpdateRepo struct{ *fakeUserRepo }

func (r *errorOnUpdateRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return errors.New("update failed")
}

// ── GetUserForSignatureUpdate: stale expected_version → ErrVersionConflict (TC-NEW-10) ──

// LLD §5.5 / §17 / §9.1: version_conflict → 409 when record_version in DB does
// not match expected_version supplied by the client (optimistic concurrency guard).
func TestGetUserForSignatureUpdate_StaleVersion_VersionConflict(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.RecordVersion = 5
	repo.users[userID] = u
	svc := newSvc(repo)

	stale := int64(3) // DB version is 5; client sends 3 — stale
	_, _, err := svc.GetUserForSignatureUpdate(context.Background(), tenantID, userID,
		"tenant/user.png", "sha256abc", "v1", &stale)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrVersionConflict),
		"stale expected_version must return ErrVersionConflict → HTTP 409")
}

type alwaysErrorRepo struct {
	err error
}

func (r *alwaysErrorRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrorRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrorRepo) Upsert(_ context.Context, _ *domain.User) error { return nil }
func (r *alwaysErrorRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.err
}
func (r *alwaysErrorRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *alwaysErrorRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *alwaysErrorRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *alwaysErrorRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *alwaysErrorRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *alwaysErrorRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *alwaysErrorRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

func (r *alwaysErrorRepo) Insert(_ context.Context, _ *domain.User) (bool, error) { return true, nil }

func (r *alwaysErrorRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

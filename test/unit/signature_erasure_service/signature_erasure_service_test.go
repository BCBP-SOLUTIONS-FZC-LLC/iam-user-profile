package signature_erasure_service_test

// LLD v10 §8.7 K2 — signature-erasure reconciler tests.
//
// The reconciler service wraps the pending-set walk + DeleteAllVersions +
// flag clear. Each test exercises one branch:
//   • happy path: version-complete deletion + flag cleared
//   • S3 failure: flag left set, error surfaced, next tick retries
//   • empty pending set: quick exit with zero attempts
//   • partial batch: one row succeeds, one fails, both are counted
//   • nil ObjectStore: wired-wrong panic guard

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── stubs ────────────────────────────────────────────────────────────────────

// stubUserRepo satisfies the full port.UserRepository — only the four methods
// the reconciler touches carry behaviour; the rest are unreachable no-ops.
type stubUserRepo struct {
	pending     []port.PendingErasure
	cleared     map[uuid.UUID]bool
	listErr     error
	clearErr    error
	clearErrFor map[uuid.UUID]error // per-row ClearSignatureErasurePending failure
	listLimits  []int               // every limit passed to ListSignatureErasurePending
}

func newRepo(pending ...port.PendingErasure) *stubUserRepo {
	return &stubUserRepo{pending: pending, cleared: map[uuid.UUID]bool{}}
}

func (r *stubUserRepo) ListSignatureErasurePending(_ context.Context, limit int) ([]port.PendingErasure, error) {
	r.listLimits = append(r.listLimits, limit)
	return r.pending, r.listErr
}
func (r *stubUserRepo) ClearSignatureErasurePending(_ context.Context, _, userID uuid.UUID, _ string) error {
	if r.clearErr != nil {
		return r.clearErr
	}
	if err := r.clearErrFor[userID]; err != nil {
		return err
	}
	r.cleared[userID] = true
	return nil
}
func (r *stubUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *stubUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}
func (r *stubUserRepo) FindByID(context.Context, uuid.UUID, uuid.UUID) (*domain.User, error) {
	return nil, nil
}
func (r *stubUserRepo) FindManyByIDs(context.Context, uuid.UUID, []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *stubUserRepo) Upsert(context.Context, *domain.User) error         { return nil }
func (r *stubUserRepo) Update(context.Context, *domain.User, *int64) error { return nil }
func (r *stubUserRepo) UpsertPrimaryEmail(context.Context, uuid.UUID, uuid.UUID, string) error {
	return nil
}
func (r *stubUserRepo) SoftDelete(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (r *stubUserRepo) TouchLastIdpSync(context.Context, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

// ── ObjectStore stub — only DeleteAllVersions carries behaviour ─────────────

type stubObjectStore struct {
	deletedKeys []string
	failFor     map[string]error
}

func newStore() *stubObjectStore {
	return &stubObjectStore{failFor: map[string]error{}}
}
func (s *stubObjectStore) DeleteAllVersions(_ context.Context, key string) error {
	if e := s.failFor[key]; e != nil {
		return e
	}
	s.deletedKeys = append(s.deletedKeys, key)
	return nil
}
func (s *stubObjectStore) PresignPut(context.Context, uuid.UUID, uuid.UUID, string, int64) (*port.PresignResult, error) {
	return nil, nil
}
func (s *stubObjectStore) PresignGet(context.Context, string, string) (string, error) { return "", nil }
func (s *stubObjectStore) Delete(context.Context, string) error                       { return nil }
func (s *stubObjectStore) ComputeHash(context.Context, string) (string, string, error) {
	return "", "", nil
}

// ── LLD-v10 T-09: happy-path reconcile clears the flag ───────────────────────

func TestSignatureErasureService_Reconcile_ClearsFlag(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newRepo(port.PendingErasure{TenantID: tenantID, UserID: userID, SignatureKey: "t/u/signature"})
	store := newStore()
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Attempted)
	assert.Equal(t, 1, res.Cleared)
	assert.Equal(t, 0, res.Failed)
	assert.Contains(t, store.deletedKeys, "t/u/signature")
	assert.True(t, repo.cleared[userID], "flag must be cleared after successful erasure")
}

// ── LLD-v10 T-10: S3 error leaves the marker set for retry on next tick ──────

func TestSignatureErasureService_Reconcile_S3ErrorLeavesFlag(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	key := "t/u/signature"
	repo := newRepo(port.PendingErasure{TenantID: tenantID, UserID: userID, SignatureKey: key})
	store := newStore()
	store.failFor[key] = errors.New("S3 AccessDenied")
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Equal(t, 1, res.Attempted)
	assert.Equal(t, 0, res.Cleared)
	assert.Equal(t, 1, res.Failed)
	assert.False(t, repo.cleared[userID], "flag must remain set for retry")
}

// ── LLD-v10 T-11: empty pending set is a fast no-op ──────────────────────────

func TestSignatureErasureService_Reconcile_EmptyPending(t *testing.T) {
	t.Parallel()
	repo := newRepo()
	store := newStore()
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Attempted)
	assert.Equal(t, 0, res.Cleared)
	assert.Equal(t, 0, res.Failed)
	assert.Empty(t, store.deletedKeys)
}

// ── LLD-v10 T-12: partial batch — one success, one failure ───────────────────

func TestSignatureErasureService_Reconcile_PartialBatch(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	okUser := uuid.New()
	failUser := uuid.New()
	okKey := "t/ok/signature"
	failKey := "t/fail/signature"
	repo := newRepo(
		port.PendingErasure{TenantID: tenantID, UserID: okUser, SignatureKey: okKey},
		port.PendingErasure{TenantID: tenantID, UserID: failUser, SignatureKey: failKey},
	)
	store := newStore()
	store.failFor[failKey] = errors.New("SlowDown")
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Equal(t, 2, res.Attempted)
	assert.Equal(t, 1, res.Cleared)
	assert.Equal(t, 1, res.Failed)
	assert.True(t, repo.cleared[okUser])
	assert.False(t, repo.cleared[failUser])
}

// ── LLD-v10 T-13: nil ObjectStore is a wiring error surfaced early ───────────

func TestSignatureErasureService_Reconcile_NilStore_ReturnsError(t *testing.T) {
	t.Parallel()
	svc := service.NewSignatureErasureService(newRepo(), nil)
	_, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "object store is nil")
}

// ── LLD-v10 T-32: ListSignatureErasurePending error propagates ───────────────

func TestSignatureErasureService_Reconcile_ListError_Propagates(t *testing.T) {
	t.Parallel()
	repo := newRepo()
	repo.listErr = errors.New("db timeout")
	svc := service.NewSignatureErasureService(repo, newStore())
	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Equal(t, 0, res.Attempted)
	assert.ErrorIs(t, err, repo.listErr)
}

// ── LLD-v10 T-33: empty signature_key skips DeleteAllVersions, still clears flag ─

func TestSignatureErasureService_Reconcile_EmptySignatureKey_ClearsWithoutS3Call(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newRepo(port.PendingErasure{
		TenantID:     tenantID,
		UserID:       userID,
		SignatureKey: "", // pre-migration user or already-erased row
	})
	store := newStore()
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Cleared)
	assert.Empty(t, store.deletedKeys, "no S3 call when signature_key is empty")
	assert.True(t, repo.cleared[userID], "flag still cleared even with empty key")
}

// ── LLD-v10 T-34: ClearSignatureErasurePending error is counted as a failure ─

func TestSignatureErasureService_Reconcile_ClearError_CountsAsFailure(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newRepo(port.PendingErasure{
		TenantID:     tenantID,
		UserID:       userID,
		SignatureKey: "t/u/signature",
	})
	repo.clearErr = errors.New("update failed")
	store := newStore()
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	// S3 delete succeeded but the flag-clear failed — treated as a failure so
	// the next tick retries and the reconciler doesn't get stuck.
	assert.Equal(t, 1, res.Attempted)
	assert.Equal(t, 0, res.Cleared)
	assert.Equal(t, 1, res.Failed)
	assert.Contains(t, store.deletedKeys, "t/u/signature")
}

// ── LLD-v10 T-57: a clear-flag failure is per-row; sibling rows are unaffected ─

func TestSignatureErasureService_Reconcile_ClearError_IsPerRow_SiblingCleared(t *testing.T) {
	t.Parallel()
	tenantID, failing, healthy := uuid.New(), uuid.New(), uuid.New()
	repo := newRepo(
		port.PendingErasure{TenantID: tenantID, UserID: failing, SignatureKey: "t/a/signature"},
		port.PendingErasure{TenantID: tenantID, UserID: healthy, SignatureKey: "t/b/signature"},
	)
	clearErr := errors.New("update failed")
	repo.clearErrFor = map[uuid.UUID]error{failing: clearErr}
	store := newStore()
	svc := service.NewSignatureErasureService(repo, store)

	res, err := svc.Reconcile(context.Background(), 10)
	// Not fatal: the batch runs to the end and reports the first error.
	require.ErrorIs(t, err, clearErr)
	assert.Equal(t, 2, res.Attempted)
	assert.Equal(t, 1, res.Failed)
	assert.Equal(t, 1, res.Cleared, "the sibling row is still cleared")
	assert.Equal(t, map[string]int{"clear_flag": 1}, res.FailuresByReason)
	assert.False(t, repo.cleared[failing], "the failed row stays pending for the next run")
	assert.True(t, repo.cleared[healthy], "the sibling row's flag is cleared")
	assert.ElementsMatch(t, []string{"t/a/signature", "t/b/signature"}, store.deletedKeys,
		"both S3 objects were erased; only the DB flag update of the first failed")
}

// ── LLD-v10 T-35: batchSize <= 0 falls back to internal default (100) ────────

func TestSignatureErasureService_Reconcile_BatchSizeZero_UsesDefault(t *testing.T) {
	t.Parallel()

	// Original case (restored): an empty repo with batch size 0.
	t.Run("empty repo", func(t *testing.T) {
		t.Parallel()
		svc := service.NewSignatureErasureService(newRepo(), newStore())
		res, err := svc.Reconcile(context.Background(), 0)
		require.NoError(t, err)
		assert.Equal(t, 0, res.Attempted, "zero pending → zero attempted regardless of batch size")
	})

	t.Run("pending rows, limit forwarded unchanged", func(t *testing.T) {
		t.Parallel()
		reconcileBatchSizeZeroWithRows(t)
	})
}

// The reconciler forwards batchSize to ListSignatureErasurePending
// unchanged; the stub records the requested limit.
func reconcileBatchSizeZeroWithRows(t *testing.T) {
	t.Helper()
	tenantID, userA, userB := uuid.New(), uuid.New(), uuid.New()
	repo := newRepo(
		port.PendingErasure{TenantID: tenantID, UserID: userA, SignatureKey: "t/a/signature"},
		port.PendingErasure{TenantID: tenantID, UserID: userB, SignatureKey: "t/b/signature"},
	)
	svc := service.NewSignatureErasureService(repo, newStore())
	res, err := svc.Reconcile(context.Background(), 0)
	require.NoError(t, err, "batch size 0 must not fail the reconciler")
	// The service forwards 0 unchanged: the repository owns the default
	// (user_repository.ListSignatureErasurePending, proven by T-72).
	assert.Equal(t, []int{0}, repo.listLimits)
	assert.Equal(t, 2, res.Attempted, "rows returned by the repo are processed")
	assert.Equal(t, 2, res.Cleared)
	assert.Zero(t, res.Failed)
}

func (r *stubUserRepo) Insert(_ context.Context, _ *domain.User) (bool, error) { return true, nil }

func (r *stubUserRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

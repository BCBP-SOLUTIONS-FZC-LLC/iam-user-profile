package provisioning_service_test

// LLD v10 coverage-closing tests. Every case here targets a branch that was
// present in the code but not exercised by the primary v10 tests:
//
//   • sweepInboundDelegates: avail==nil early return
//   • sweepInboundDelegates: ClearInboundDelegates repo error is swallowed
//   • sweepInboundDelegates: publisher.EnqueueCtx error is swallowed
//   • sweepInboundDelegates: cache.Delete error is swallowed
//   • PatchIdentity: TouchLastIdpSync error propagates
//   • PatchIdentity: post-commit FindByID error propagates
//
// The goal is 100% coverage of the LLD v10 additions in provisioning_service.go.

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

// ── LLD-v10 T-24: sweep is a no-op when the service was built without an availability repo ─

func TestSweepInboundDelegates_NilAvailRepo_NoOp(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	// Pass nil for the availability repo to reach the early-return guard.
	svc := service.NewProvisioningService(
		repo, nil,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	// The seed path calls avail.Upsert; skip Provision and go directly to
	// SoftDelete so we only exercise sweepInboundDelegates' nil-check.
	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, target))
}

// ── LLD-v10 T-25: sweep swallows ClearInboundDelegates errors ────────────────

type errClearAvailRepo struct {
	*fixtures.FakeAvailabilityRepo
	err error
}

func (r *errClearAvailRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]uuid.UUID, error) {
	return nil, r.err
}

// LLD §8.7 J1 (post-fix): sweep is now co-transactional with SoftDelete —
// a ClearInboundDelegates failure MUST roll back the entire transaction so
// the users UPDATE and the sweep either both commit or both fail. The
// previous "best-effort" behaviour left dangling delegate pointers on crash.
func TestSweepInboundDelegates_ClearError_RollsBackTx(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := &errClearAvailRepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		err:                  errors.New("db down"),
	}
	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	err := svc.SoftDelete(context.Background(), tenantID, target)
	require.Error(t, err)
	require.Contains(t, err.Error(), "clear inbound delegates")
}

// ── LLD-v10 T-26: sweep swallows EnqueueCtx errors ───────────────────────────

// erroringPublisher lets us force EnqueueCtx to fail without breaking the
// primary UserDeleted enqueue that runs inside the tx (which uses a real
// MockContextEventPublisher).
type erroringPublisher struct{ err error }

func (e *erroringPublisher) EnqueueCtx(_ context.Context, _ *domain.DomainEvent) error {
	return e.err
}

func TestSweepInboundDelegates_EnqueueError_Swallowed(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	delegator := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{
		UserID: delegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateID: &target,
	}

	// Outer context carries an always-erroring publisher, so the sweep's
	// EnqueueCtx call fails but the primary SoftDelete tx still succeeds.
	badPub := &erroringPublisher{err: errors.New("outbox unreachable")}
	ctx := port.WithEventPublisher(context.Background(), badPub)

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		// tx path uses a captured (real) publisher for the UserDeleted event.
		&fixtures.FakeTxRunner{Publisher: fixtures.NewMockContextEventPublisher()},
	)
	require.NoError(t, svc.SoftDelete(ctx, tenantID, target),
		"sweep EnqueueCtx error must be swallowed — the row is already cleared")
}

// ── LLD-v10 T-27: sweep swallows cache.Delete errors ─────────────────────────

func TestSweepInboundDelegates_CacheDeleteError_Swallowed(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	delegator := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{
		UserID: delegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateID: &target,
	}

	// FailingOnDeleteMockCache surfaces Delete errors but succeeds on Set.
	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		nil,
		&fixtures.FakeTxRunner{},
	)
	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, target))
}

// ── LLD-v10 T-28: PatchIdentity propagates TouchLastIdpSync error ────────────

// touchErrRepo returns an error from TouchLastIdpSync; other methods delegate
// to the shared fakeUserRepo behaviour.
type touchErrRepo struct {
	*fakeUserRepo
	touchErr error
}

func (r *touchErrRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return r.touchErr
}

func TestPatchIdentity_TouchLastIdpSyncError_Propagates(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	base.users[userID] = fixtures.NewUser(tenantID, userID)
	repo := &touchErrRepo{fakeUserRepo: base, touchErr: errors.New("touch failed")}

	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	// Input carries only EventTime — with no identity fields to fold into,
	// PatchIdentity still uses the separate TouchLastIdpSync path (only the
	// identity-plus-event_time flow folds it into Update to save a
	// record_version bump). This exercises the standalone TouchLastIdpSync
	// error branch.
	et := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, EventTime: &et,
	})
	require.Error(t, err, "TouchLastIdpSync error must abort the tx")
	assert.ErrorIs(t, err, repo.touchErr)
}

// ── LLD-v10 T-29: PatchIdentity propagates post-commit FindByID error ────────

// firstOKThenErrRepo: FindByID succeeds on the first call (initial load) and
// fails on the second (post-commit refresh). Uses a call counter.
type firstOKThenErrRepo struct {
	*fakeUserRepo
	calls   int
	failErr error
}

func (r *firstOKThenErrRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	r.calls++
	if r.calls > 1 {
		return nil, r.failErr
	}
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

func TestPatchIdentity_PostCommitFindByIDError_Propagates(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	base.users[userID] = fixtures.NewUser(tenantID, userID)
	repo := &firstOKThenErrRepo{fakeUserRepo: base, failErr: errors.New("db went away")}

	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	email := "x@x.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &email,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, repo.failErr,
		"post-commit refresh error surfaces as the caller's error")
}

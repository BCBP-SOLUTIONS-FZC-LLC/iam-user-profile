package provisioning_service_test

// LLD v10 coverage-closing tests. Every case here targets a branch that was
// present in the code but not exercised by the primary v10 tests:
//
//   • sweepInboundDelegates: avail==nil early return
//   • sweepInboundDelegates: ClearInboundDelegates repo error is swallowed
//   • sweepInboundDelegates: publisher.Enqueue error is swallowed
//   • sweepInboundDelegates: cache.Delete error is swallowed
//   • PatchIdentity: TouchLastIdpSync error propagates
//   • PatchIdentity: post-commit FindByID error propagates
//
// The goal is 100% coverage of the LLD v10 additions in provisioning_service.go.

import (
	"context"
	"errors"
	"sync"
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

func (r *errClearAvailRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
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

// ── LLD-v10 T-26: a sweep Enqueue error aborts the delete (LLD §4.2 J1, §8.7) ─
//
// The sweep's UserAvailabilityChanged events are enqueued in the SAME tx as the
// soft-delete, so an enqueue failure is returned and aborts the whole delete
// (rollback on real Postgres: test/integration/delete_rollback_test.go). The
// old "…_Swallowed" test asserted the opposite and passed only because
// FakeTxRunner replaced its erroring publisher, so the error never happened.

// sweepTxRunner is a test-local port.TxRunner that puts pub in the tx context
// (instead of fixtures.FakeTxRunner's MockEventPublisher).
type sweepTxRunner struct{ pub port.EventPublisher }

func (r sweepTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(port.WithEventPublisher(ctx, r.pub))
}

// sweepPublisher records every enqueue and fails the failOnAvail-th
// UserAvailabilityChanged (0 = never fail). UserDeleted/UserStatusChanged,
// enqueued before the sweep, always succeed.
type sweepPublisher struct {
	mu          sync.Mutex
	failOnAvail int
	availTries  int
	availOK     []*domain.DomainEvent
	other       []string
	err         error
}

func (p *sweepPublisher) Enqueue(_ context.Context, e *domain.DomainEvent) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.Type != domain.EventUserAvailabilityChanged {
		p.other = append(p.other, e.Type)
		return nil
	}
	p.availTries++
	if p.failOnAvail > 0 && p.availTries == p.failOnAvail {
		return p.err
	}
	p.availOK = append(p.availOK, e)
	return nil
}

// sweepFixture: target user plus n OOO delegators whose pointer names target.
func sweepFixture(n int) (tenantID, target uuid.UUID, delegators []uuid.UUID, repo *fakeUserRepo, availRepo *fixtures.FakeAvailabilityRepo) {
	tenantID, target = uuid.New(), uuid.New()
	repo = newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)
	availRepo = fixtures.NewFakeAvailabilityRepo()
	for i := 0; i < n; i++ {
		d := uuid.New()
		delegators = append(delegators, d)
		availRepo.Avails[d] = &domain.Availability{
			UserID: d, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &target,
		}
	}
	return tenantID, target, delegators, repo, availRepo
}

func TestSweepInboundDelegates_EnqueueError_AbortsSweep(t *testing.T) {
	t.Parallel()
	tenantID, target, delegators, repo, availRepo := sweepFixture(3)
	enqueueErr := errors.New("outbox unreachable")
	pub := &sweepPublisher{failOnAvail: 2, err: enqueueErr}

	cache := fixtures.NewMockCache()
	for _, d := range delegators {
		require.NoError(t, cache.Refresh(context.Background(), cache.UserKey(tenantID, d), []byte("cached"), time.Minute))
	}
	svc := service.NewProvisioningService(repo, availRepo, fixtures.NewFakePreferencesRepo(), cache, nil, sweepTxRunner{pub: pub})

	err := svc.SoftDelete(context.Background(), tenantID, target)

	// The error reaches the caller (the real TxRunner then rolls back).
	require.ErrorIs(t, err, enqueueErr)
	assert.Contains(t, err.Error(), "enqueue availability event for delegator")
	// The sweep stopped at the failing delegator: the third is never processed.
	assert.Equal(t, 2, pub.availTries, "no further delegators after the failed enqueue")
	assert.Len(t, pub.availOK, 1)
	assert.Equal(t, []string{domain.EventUserDeleted, domain.EventUserStatusChanged}, pub.other,
		"the delete's own events were enqueued before the sweep")
	// Post-commit work did not run: delegator caches were not invalidated.
	for _, d := range delegators {
		v, gerr := cache.Get(context.Background(), cache.UserKey(tenantID, d))
		require.NoError(t, gerr)
		assert.Equal(t, []byte("cached"), v, "no post-commit cache invalidation after an aborted sweep")
	}
}

// Companion to the test above (keeps the success path the old test executed):
// with no enqueue failure the sweep emits exactly one UserAvailabilityChanged
// per delegator — pointer cleared, OOO status kept — and the delete succeeds.
func TestSweepInboundDelegates_EnqueueSucceeds_OneEventPerDelegator(t *testing.T) {
	t.Parallel()
	tenantID, target, delegators, repo, availRepo := sweepFixture(2)
	pub := &sweepPublisher{}
	svc := service.NewProvisioningService(repo, availRepo, fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, sweepTxRunner{pub: pub})

	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, target))

	require.Len(t, pub.availOK, 2, "one event per delegator")
	got := make([]uuid.UUID, 0, len(pub.availOK))
	for _, e := range pub.availOK {
		got = append(got, e.UserID)
		payload, ok := e.Data.(domain.UserAvailabilityChangedPayload)
		require.True(t, ok, "payload type %T", e.Data)
		assert.Nil(t, payload.DelegateUserID, "pointer cleared in the event")
		assert.Equal(t, domain.AvailabilityOOO, payload.Status, "delegator stays OOO")
	}
	assert.ElementsMatch(t, delegators, got)
	for _, d := range delegators {
		assert.Nil(t, availRepo.Avails[d].DelegateUserID, "pointer cleared in the repo")
	}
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
		Status: domain.AvailabilityOOO, DelegateUserID: &target,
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

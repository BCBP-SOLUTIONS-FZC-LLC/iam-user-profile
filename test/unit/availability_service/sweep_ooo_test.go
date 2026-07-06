package availability_service_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── helpers ───────────────────────────────────────────────────────────────────

// expiredOOORepo overrides ResetExpiredOOO so we can inject test rows.
type expiredOOORepo struct {
	*fixtures.FakeAvailabilityRepo
	expired  []*domain.Availability
	resetErr error
}

func (r *expiredOOORepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return r.expired, r.resetErr
}

// sweepUserRepo is a minimal port.UserRepository stub (SweepExpiredOOO never calls it).
type sweepUserRepo struct{}

func (r *sweepUserRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *sweepUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *sweepUserRepo) Upsert(_ context.Context, u *domain.User) error           { return nil }
func (r *sweepUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return nil }
func (r *sweepUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *sweepUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }

// errorTxRunner always returns the given error from RunInTx.
type errorTxRunner struct{ err error }

func (r *errorTxRunner) RunInTx(_ context.Context, _ func(context.Context) error) error {
	return r.err
}

// firstCallErrorTxRunner errors only on the first RunInTx call; subsequent calls succeed.
type firstCallErrorTxRunner struct {
	mu       sync.Mutex
	calls    int
	firstErr error
}

func (r *firstCallErrorTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	r.mu.Lock()
	r.calls++
	n := r.calls
	r.mu.Unlock()
	if n == 1 {
		return r.firstErr
	}
	return fn(ctx)
}

func newSweepSvc(availRepo *expiredOOORepo, txRunner service.TxRunner) *service.AvailabilityService {
	return service.NewAvailabilityService(availRepo, &sweepUserRepo{}, fixtures.NewMockCache(), txRunner)
}

// ── TestSweepExpiredOOO_NoExpiredRows ─────────────────────────────────────────

func TestSweepExpiredOOO_NoExpiredRows(t *testing.T) {
	t.Parallel()
	repo := &expiredOOORepo{FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo()}
	svc := newSweepSvc(repo, &fixtures.FakeTxRunner{})

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), count)
}

// ── TestSweepExpiredOOO_ResetError_Propagated ─────────────────────────────────

func TestSweepExpiredOOO_ResetError_Propagated(t *testing.T) {
	t.Parallel()
	resetErr := errors.New("db down")
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		resetErr:             resetErr,
	}
	svc := newSweepSvc(repo, &fixtures.FakeTxRunner{})

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(0), count)
	assert.ErrorIs(t, err, resetErr)
}

// ── TestSweepExpiredOOO_WithExpiredRows_EmitsEvents ───────────────────────────

func TestSweepExpiredOOO_WithExpiredRows_EmitsEvents(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: id1, TenantID: tenantID, Status: domain.AvailabilityOOO},
			{UserID: id2, TenantID: tenantID, Status: domain.AvailabilityOOO},
		},
	}
	pub := fixtures.NewMockContextEventPublisher()
	svc := newSweepSvc(repo, &fixtures.FakeTxRunner{Publisher: pub})

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)

	events := pub.Events()
	require.Len(t, events, 2)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[0].Type)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[1].Type)
}

// ── TestSweepExpiredOOO_NoPublisher_CountsRows ────────────────────────────────
// FakeTxRunner.Publisher == nil → port.EventPublisherFromContext returns ok=false;
// the inner fn returns nil, rows are still counted.

func TestSweepExpiredOOO_NoPublisher_CountsRows(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
		},
	}
	svc := newSweepSvc(repo, &fixtures.FakeTxRunner{}) // Publisher is nil

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)
}

// ── TestSweepExpiredOOO_EmitError_RecordsFirstError ───────────────────────────

func TestSweepExpiredOOO_EmitError_RecordsFirstError(t *testing.T) {
	t.Parallel()
	emitErr := errors.New("outbox full")
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: uuid.New(), TenantID: uuid.New(), Status: domain.AvailabilityOOO},
		},
	}
	svc := newSweepSvc(repo, &errorTxRunner{err: emitErr})

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(1), count)
	assert.ErrorIs(t, err, emitErr)
}

// ── TestSweepExpiredOOO_MultipleRows_FirstEmitError_OthersSucceed ─────────────
// Only the first RunInTx call errors; subsequent calls succeed (fn runs with no publisher,
// returns nil). firstErr is captured from the first failure only.

func TestSweepExpiredOOO_MultipleRows_FirstEmitError_OthersSucceed(t *testing.T) {
	t.Parallel()
	firstErr := errors.New("first emit failed")
	tenantID := uuid.New()
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
		},
	}
	runner := &firstCallErrorTxRunner{firstErr: firstErr}
	svc := newSweepSvc(repo, runner)

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(3), count)
	assert.ErrorIs(t, err, firstErr)
}

// ── SweepExpiredOOO: cache.Delete failure sets firstErr (line 122-124) ────────

// When the event is published but the subsequent cache.Delete fails,
// the error is recorded as firstErr and returned.
func TestSweepExpiredOOO_CacheDeleteError_ReturnedAsFirstErr(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userID := uuid.New()
	repo := &expiredOOORepo{
		expired: []*domain.Availability{
			{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable},
		},
	}
	pub := fixtures.NewMockContextEventPublisher()
	cacheErr := errors.New("cache delete failed")
	cache := fixtures.NewFailingOnDeleteMockCache(cacheErr)
	svc := service.NewAvailabilityService(
		repo,
		&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)},
		cache,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(1), count)
	assert.ErrorIs(t, err, cacheErr, "cache delete error must be returned as firstErr")
}

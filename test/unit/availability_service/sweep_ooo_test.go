package availability_service_test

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

// ── helpers ───────────────────────────────────────────────────────────────────

// expiredOOORepo overrides ResetExpiredOOOAtomic so we can inject test rows.
// The atomic method invokes enqueueFn per expired row; when enqueueFn errors
// the row is not counted (production transaction would roll back).
type expiredOOORepo struct {
	*fixtures.FakeAvailabilityRepo
	expired  []*domain.Availability
	resetErr error
}

func (r *expiredOOORepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return r.expired, r.resetErr
}

func (r *expiredOOORepo) ResetExpiredOOOAtomic(
	ctx context.Context,
	enqueueFn func(context.Context, *domain.Availability) error,
) (int, error) {
	if r.resetErr != nil {
		return 0, r.resetErr
	}
	count := 0
	var firstErr error
	for _, a := range r.expired {
		if err := enqueueFn(ctx, a); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue // row rolls back — not counted
		}
		count++
	}
	return count, firstErr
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
func (r *sweepUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *sweepUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *sweepUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *sweepUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *sweepUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// sweepPublisher is a simple port.EventPublisher for testing the atomic sweep.
// It records every event that would be enqueued and can be configured to fail
// on the first call, always, or never.
type sweepPublisher struct {
	mu        sync.Mutex
	events    []*domain.DomainEvent
	firstErr  error
	alwaysErr error
	calls     int
}

func (p *sweepPublisher) Enqueue(_ context.Context, e *domain.DomainEvent) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.alwaysErr != nil {
		return p.alwaysErr
	}
	if p.calls == 1 && p.firstErr != nil {
		return p.firstErr
	}
	p.events = append(p.events, e)
	return nil
}

func (p *sweepPublisher) Events() []*domain.DomainEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*domain.DomainEvent, len(p.events))
	copy(out, p.events)
	return out
}

func newSweepSvc(availRepo *expiredOOORepo, pub *sweepPublisher) *service.AvailabilityService {
	return service.NewAvailabilityService(availRepo, &sweepUserRepo{}, fixtures.NewMockCache(), pub, &fixtures.FakeTxRunner{})
}

// ── TestSweepExpiredOOO_NoExpiredRows ─────────────────────────────────────────

func TestSweepExpiredOOO_NoExpiredRows(t *testing.T) {
	t.Parallel()
	repo := &expiredOOORepo{FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo()}
	svc := newSweepSvc(repo, &sweepPublisher{})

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
	svc := newSweepSvc(repo, &sweepPublisher{})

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
	pub := &sweepPublisher{}
	svc := newSweepSvc(repo, pub)

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)

	events := pub.Events()
	require.Len(t, events, 2)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[0].Type)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[1].Type)
}

// ── TestSweepExpiredOOO_NoPublisher_LegacyPath ────────────────────────────────
// When pub is nil, the service falls back to the legacy non-atomic path
// (ResetExpiredOOO) and emits no events, but still counts and cache-invalidates.

func TestSweepExpiredOOO_NoPublisher_LegacyPath(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
			{UserID: uuid.New(), TenantID: tenantID, Status: domain.AvailabilityOOO},
		},
	}
	svc := service.NewAvailabilityService(repo, &sweepUserRepo{}, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	count, err := svc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)
}

// ── TestSweepExpiredOOO_EmitError_RowRollsBack ────────────────────────────────
// When enqueueFn returns an error the row's transaction rolls back — the row is
// not counted as reset. The first error is returned so the sweep can log it.

func TestSweepExpiredOOO_EmitError_RowRollsBack(t *testing.T) {
	t.Parallel()
	emitErr := errors.New("outbox full")
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: uuid.New(), TenantID: uuid.New(), Status: domain.AvailabilityOOO},
		},
	}
	svc := newSweepSvc(repo, &sweepPublisher{alwaysErr: emitErr})

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(0), count, "failed row must not be counted (transaction rolled back)")
	assert.ErrorIs(t, err, emitErr)
}

// ── TestSweepExpiredOOO_MultipleRows_FirstEmitError_OthersSucceed ─────────────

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
	pub := &sweepPublisher{firstErr: firstErr}
	svc := newSweepSvc(repo, pub)

	count, err := svc.SweepExpiredOOO(context.Background())
	// First row rolls back (not counted); rows 2 and 3 succeed.
	assert.Equal(t, int64(2), count)
	assert.ErrorIs(t, err, firstErr)
}

// ── TestSweepExpiredOOO_CacheDeleteError_LoggedNotReturned ────────────────────
// Cache is a soft dependency (LLD §6.4). A cache.Delete failure after the
// atomic UPDATE+enqueue commit must NOT surface as an error — the row is
// already reset and the event is already durably queued. The short TTL will
// self-heal any stale cache entry.

func TestSweepExpiredOOO_CacheDeleteError_LoggedNotReturned(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userID := uuid.New()
	repo := &expiredOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		expired: []*domain.Availability{
			{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable},
		},
	}
	cacheErr := errors.New("cache delete failed")
	cache := fixtures.NewFailingOnDeleteMockCache(cacheErr)
	pub := &sweepPublisher{}
	svc := service.NewAvailabilityService(
		repo,
		&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)},
		cache, pub,
		&fixtures.FakeTxRunner{},
	)

	count, err := svc.SweepExpiredOOO(context.Background())
	assert.Equal(t, int64(1), count)
	assert.NoError(t, err, "cache delete errors must be logged, not returned")
}

func (r *sweepUserRepo) Insert(_ context.Context, _ *domain.User) (bool, error) { return true, nil }

func (r *sweepUserRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

package availability_service_test

// Unit tests for AvailabilityService.ActivatePendingOOO — the forward-sweep
// half of the cross-service future-OOO bug fix (LLD §8.6a), counterpart to
// sweep_ooo_test.go's SweepExpiredOOO coverage. Mirrors that file's fake
// shapes and test structure.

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

// pendingOOORepo overrides ActivatePendingOOOAtomic so tests can inject rows
// due for activation (or missed-window clearing) without a real database.
// Embedding *fixtures.FakeAvailabilityRepo satisfies the rest of
// port.AvailabilityRepository; adding this method additionally satisfies
// port.OOOActivator, which AvailabilityService.ActivatePendingOOO requires.
type pendingOOORepo struct {
	*fixtures.FakeAvailabilityRepo
	pending     []*domain.Availability
	activateErr error
}

func (r *pendingOOORepo) ActivatePendingOOOAtomic(
	ctx context.Context,
	enqueueFn func(context.Context, *domain.Availability) error,
) (int, error) {
	if r.activateErr != nil {
		return 0, r.activateErr
	}
	count := 0
	var firstErr error
	for _, a := range r.pending {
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

func newPendingSvc(availRepo *pendingOOORepo, pub *sweepPublisher) *service.AvailabilityService {
	return service.NewAvailabilityService(availRepo, &sweepUserRepo{}, fixtures.NewMockCache(), pub, &fixtures.FakeTxRunner{})
}

// ── TestActivatePendingOOO_NoPendingRows ──────────────────────────────────────

func TestActivatePendingOOO_NoPendingRows(t *testing.T) {
	t.Parallel()
	repo := &pendingOOORepo{FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo()}
	svc := newPendingSvc(repo, &sweepPublisher{})

	count, err := svc.ActivatePendingOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), count)
}

// ── TestActivatePendingOOO_RepoNotOOOActivator_NoOp ───────────────────────────
// A repository that only implements the core AvailabilityRepository interface
// (no ActivatePendingOOOAtomic) must not panic or error — just no-op. This is
// the same fallback existing pre-fix test doubles across the suite rely on.

func TestActivatePendingOOO_RepoNotOOOActivator_NoOp(t *testing.T) {
	t.Parallel()
	svc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(), // does not implement port.OOOActivator
		&sweepUserRepo{}, fixtures.NewMockCache(), &sweepPublisher{}, &fixtures.FakeTxRunner{},
	)

	count, err := svc.ActivatePendingOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), count)
}

// ── TestActivatePendingOOO_NoPublisher_NoOp ───────────────────────────────────
// Unlike SweepExpiredOOO, there is no legacy non-atomic activation path (none
// existed before this fix), so a nil publisher is a logged no-op rather than
// a fallback query.

func TestActivatePendingOOO_NoPublisher_NoOp(t *testing.T) {
	t.Parallel()
	repo := &pendingOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		pending: []*domain.Availability{
			{UserID: uuid.New(), TenantID: uuid.New(), Status: domain.AvailabilityOOO},
		},
	}
	svc := service.NewAvailabilityService(repo, &sweepUserRepo{}, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})

	count, err := svc.ActivatePendingOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), count, "no publisher configured must no-op, not silently activate without an event")
}

// ── TestActivatePendingOOO_AtomicError_Propagated ─────────────────────────────

func TestActivatePendingOOO_AtomicError_Propagated(t *testing.T) {
	t.Parallel()
	activateErr := errors.New("db down")
	repo := &pendingOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		activateErr:          activateErr,
	}
	svc := newPendingSvc(repo, &sweepPublisher{})

	count, err := svc.ActivatePendingOOO(context.Background())
	assert.Equal(t, int64(0), count)
	assert.ErrorIs(t, err, activateErr)
}

// ── TestActivatePendingOOO_WithPendingRows_EmitsEvents ────────────────────────

func TestActivatePendingOOO_WithPendingRows_EmitsEvents(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := &pendingOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		pending: []*domain.Availability{
			// Activated: status flips to ooo.
			{UserID: id1, TenantID: tenantID, Status: domain.AvailabilityOOO},
			// Missed-window clear: status reported as whatever it reverted to.
			{UserID: id2, TenantID: tenantID, Status: domain.AvailabilityAvailable},
		},
	}
	pub := &sweepPublisher{}
	svc := newPendingSvc(repo, pub)

	count, err := svc.ActivatePendingOOO(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)

	events := pub.Events()
	require.Len(t, events, 2)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[0].Type)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[1].Type)
}

// ── TestActivatePendingOOO_EmitError_RowRollsBack ─────────────────────────────

func TestActivatePendingOOO_EmitError_RowRollsBack(t *testing.T) {
	t.Parallel()
	emitErr := errors.New("outbox full")
	repo := &pendingOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		pending: []*domain.Availability{
			{UserID: uuid.New(), TenantID: uuid.New(), Status: domain.AvailabilityOOO},
		},
	}
	svc := newPendingSvc(repo, &sweepPublisher{alwaysErr: emitErr})

	count, err := svc.ActivatePendingOOO(context.Background())
	assert.Equal(t, int64(0), count, "failed row must not be counted (transaction rolled back)")
	assert.ErrorIs(t, err, emitErr)
}

// ── TestActivatePendingOOO_CacheDeleteError_LoggedNotReturned ────────────────

func TestActivatePendingOOO_CacheDeleteError_LoggedNotReturned(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userID := uuid.New()
	repo := &pendingOOORepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		pending: []*domain.Availability{
			{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO},
		},
	}
	cacheErr := errors.New("cache delete failed")
	cache := fixtures.NewFailingOnDeleteMockCache(cacheErr)
	pub := &sweepPublisher{}
	svc := service.NewAvailabilityService(repo, &sweepUserRepo{}, cache, pub, &fixtures.FakeTxRunner{})

	count, err := svc.ActivatePendingOOO(context.Background())
	assert.Equal(t, int64(1), count)
	assert.NoError(t, err, "cache delete errors must be logged, not returned")
}

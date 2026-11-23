package user_service_test

// ORDER 2V FIX C: a lock loser in EnsureSelfProvisioned waits briefly for the
// winner's commit instead of returning 404 from a single immediate re-read.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// foundOnCallRepo returns ErrUserNotFound until FindByID call number foundOn
// (0 = never found), then the user. Other methods come from the embedded repo.
type foundOnCallRepo struct {
	*firstCallNotFoundRepo
	mu      sync.Mutex
	foundOn int
	calls   int
}

func newFoundOnCallRepo(user *domain.User, foundOn int) *foundOnCallRepo {
	return &foundOnCallRepo{firstCallNotFoundRepo: &firstCallNotFoundRepo{user: user}, foundOn: foundOn}
}

func (r *foundOnCallRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.foundOn > 0 && r.calls >= r.foundOn {
		return r.user, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
}

func (r *foundOnCallRepo) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func newLoserSvc(repo *foundOnCallRepo) *service.UserService {
	return service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil,
		&lockNotAcquiredCache{MockCache: fixtures.NewMockCache()}, &fixtures.FakeTxRunner{})
}

// The winner commits while the loser is waiting: the loser gets the user.
func TestEnsureSelfProvisioned_LockLoser_FoundOnLaterRead(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	// call 1 = initial read, calls 2-3 = loser re-reads miss, call 4 hits.
	repo := newFoundOnCallRepo(fixtures.NewUser(tenantID, userID), 4)

	start := time.Now()
	u, err := newLoserSvc(repo).EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.Equal(t, 4, repo.Calls(), "stops at the first successful read")
	assert.GreaterOrEqual(t, time.Since(start), 200*time.Millisecond, "two 100 ms waits before the hit")
}

// The row never appears (e.g. the winner rolled back): same 404 as before.
func TestEnsureSelfProvisioned_LockLoser_Exhausted_StillNotFound(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFoundOnCallRepo(fixtures.NewUser(tenantID, userID), 0)

	start := time.Now()
	_, err := newLoserSvc(repo).EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	elapsed := time.Since(start)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)
	assert.Equal(t, 1+5, repo.Calls(), "initial read + 5 loser re-reads")
	assert.GreaterOrEqual(t, elapsed, 400*time.Millisecond)
	assert.Less(t, elapsed, 2*time.Second, "bounded wait")
}

// A cancelled request stops waiting at once and still answers 404.
func TestEnsureSelfProvisioned_LockLoser_CtxCancelStopsRetries(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFoundOnCallRepo(fixtures.NewUser(tenantID, userID), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := newLoserSvc(repo).EnsureSelfProvisioned(ctx, fixtures.NewRC(tenantID, userID))
	elapsed := time.Since(start)
	assert.ErrorIs(t, err, domain.ErrUserNotFound, "same 404 as before, not a ctx error")
	assert.Less(t, repo.Calls(), 1+5, "retries stop before exhaustion")
	assert.Less(t, elapsed, 350*time.Millisecond, "returns soon after ctx is done")
}

// A non-not-found error on a re-read is returned at once, not retried.
func TestEnsureSelfProvisioned_LockLoser_OtherErrorNotRetried(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := &errOnSecondReadRepo{firstCallNotFoundRepo: &firstCallNotFoundRepo{}}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil,
		&lockNotAcquiredCache{MockCache: fixtures.NewMockCache()}, &fixtures.FakeTxRunner{})
	_, err := svc.EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	assert.ErrorIs(t, err, domain.ErrDependencyUnavailable)
	assert.Equal(t, 2, repo.calls, "no retry after a non-not-found error")
}

// errOnSecondReadRepo: first FindByID is not-found, every later one is a
// dependency error.
type errOnSecondReadRepo struct {
	*firstCallNotFoundRepo
	calls int
}

func (r *errOnSecondReadRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	r.calls++
	if r.calls == 1 {
		return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return nil, domain.NewError(domain.ErrDependencyUnavailable, "database unavailable")
}

// Non-loser paths get no extra delay: an existing user is one read.
func TestEnsureSelfProvisioned_ExistingUser_NoRetryNoDelay(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFoundOnCallRepo(fixtures.NewUser(tenantID, userID), 1)
	start := time.Now()
	u, err := newLoserSvc(repo).EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.Equal(t, 1, repo.Calls())
	assert.Less(t, time.Since(start), 50*time.Millisecond)
}

// The winner path (lock acquired) creates the user with no added wait.
func TestEnsureSelfProvisioned_Winner_NoAddedDelay(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewUserService(newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{})
	start := time.Now()
	u, err := svc.EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	require.NoError(t, err)
	assert.True(t, u.Provisional)
	assert.Less(t, time.Since(start), 50*time.Millisecond)
}

// A failed lock release is logged (it used to be dropped silently) and the
// request still succeeds.
func TestEnsureSelfProvisioned_LockDeleteError_Logged(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	log := &capturingLogger{}
	svc := service.NewUserService(newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")), &fixtures.FakeTxRunner{}).WithLogger(log)
	u, err := svc.EnsureSelfProvisioned(context.Background(), fixtures.NewRC(tenantID, userID))
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.Contains(t, log.warnings(), "provision lock release failed")
}

type capturingLogger struct {
	mu   sync.Mutex
	msgs []string
}

func (l *capturingLogger) Debug(string, map[string]any) {}
func (l *capturingLogger) Info(string, map[string]any)  {}
func (l *capturingLogger) Error(string, map[string]any) {}
func (l *capturingLogger) Warn(msg string, _ map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, msg)
}
func (l *capturingLogger) warnings() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.msgs...)
}

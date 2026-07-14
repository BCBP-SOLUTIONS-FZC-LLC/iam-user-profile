package provisioning_service_test

// Coverage-closing tests for the remaining error branches in
// provisioning_service.go:
//   • PatchIdentity: pub.EnqueueCtx(userUpdated) failure → tx aborts
//   • PatchIdentity: sweepInboundDelegatesTx failure → tx aborts
//   • SoftDelete:   pub.EnqueueCtx(userDeleted)  failure → tx aborts
//   • sweepInboundDelegatesTx: per-delegator EnqueueCtx error → tx aborts
//   • invalidateDelegatorCaches: empty-slice early return
//
// Uses a txPublishingRunner that injects an always-failing publisher into
// the tx context so the enqueue calls inside RunInTx fail deterministically.

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// txPublishingRunner is a FakeTxRunner variant that injects a caller-supplied
// port.ContextEventPublisher into the tx context. Used to force EnqueueCtx
// errors on the tx-bound path (fixtures.MockContextEventPublisher always
// succeeds — we need a publisher that fails).
type txPublishingRunner struct {
	pub port.ContextEventPublisher
}

func (r *txPublishingRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(port.WithEventPublisher(ctx, r.pub))
}

type failingCtxPublisher struct{ err error }

func (p *failingCtxPublisher) EnqueueCtx(_ context.Context, _ *domain.DomainEvent) error {
	return p.err
}

// PatchIdentity: primary UserUpdated enqueue fails → tx aborts, error returned.
func TestPatchIdentity_EnqueueUserUpdatedFails_TxAborts(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&txPublishingRunner{pub: &failingCtxPublisher{err: errors.New("outbox down")}},
	)
	newTitle := "New Title"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, JobTitle: &newTitle,
	})
	require.Error(t, err, "enqueue failure inside tx must propagate")
	assert.Contains(t, err.Error(), "outbox down")
}

// SoftDelete: primary UserDeleted enqueue fails → tx aborts, error returned.
func TestSoftDelete_EnqueueUserDeletedFails_TxAborts(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&txPublishingRunner{pub: &failingCtxPublisher{err: errors.New("outbox down")}},
	)
	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outbox down")
}

// sweepInboundDelegatesTx: EnqueueCtx for a delegator fails → returns wrapped
// error containing "enqueue availability event for delegator".
func TestSoftDelete_SweepEnqueueFails_TxAborts(t *testing.T) {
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

	// failOnAvailability lets the primary UserDeleted event through but fails
	// on the sweep's UserAvailabilityChanged so we hit the sweepInboundDelegatesTx
	// enqueue-error branch specifically.
	pub := &selectiveFailingPub{failEventType: domain.EventUserAvailabilityChanged}

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&txPublishingRunner{pub: pub},
	)
	err := svc.SoftDelete(context.Background(), tenantID, target)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "enqueue availability event for delegator")
}

// selectiveFailingPub fails only when the given event_type is enqueued;
// other events succeed. Used to isolate a specific branch that would
// otherwise be masked by a broader failure.
type selectiveFailingPub struct{ failEventType string }

func (p *selectiveFailingPub) EnqueueCtx(_ context.Context, e *domain.DomainEvent) error {
	if e != nil && e.Type == p.failEventType {
		return errors.New("selective failure for " + p.failEventType)
	}
	return nil
}

// PatchIdentity with status→disabled where sweepInboundDelegatesTx errors:
// covers the `if err != nil { return err }` after the sweep call.
func TestPatchIdentity_StatusDisabled_SweepFails_TxAborts(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()

	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, target)
	u.Status = domain.UserStatusActive
	repo.users[target] = u

	availRepo := &errClearAvailRepo{
		FakeAvailabilityRepo: fixtures.NewFakeAvailabilityRepo(),
		err:                  errors.New("db down during sweep"),
	}
	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	disabled := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: target, TenantID: tenantID, Status: &disabled,
	})
	require.Error(t, err, "sweep failure during PatchIdentity disabled must abort tx")
	assert.Contains(t, err.Error(), "clear inbound delegates")
}

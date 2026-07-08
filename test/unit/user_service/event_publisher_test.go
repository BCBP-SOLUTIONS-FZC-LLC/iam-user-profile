package user_service_test

import (
	"context"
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

// TestUpdateUser_WithEventPublisher covers the EventPublisher branch
// (line: if pub, ok := port.EventPublisherFromContext(txCtx); ok).
func TestUpdateUser_WithEventPublisher_EnqueuesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	mockPub := &mockContextPublisher{}
	// TxRunner that injects the publisher into the txCtx
	txRunner := &publisherInjectingTxRunner{pub: mockPub}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), txRunner)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: ptr("Updated"),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, mockPub.calls, "event must be enqueued via EventPublisher when present in context")
}

// TestUpdateUser_OverrideFlagOnly_DoesNotEnqueueEvent covers the case where only an
// internal override flag changes (no consumer-visible field). changed_fields must
// never be empty on the wire (asyncapi.yaml: minItems: 1), so no event may be
// published — the DB write still happens, but the publish is skipped.
func TestUpdateUser_OverrideFlagOnly_DoesNotEnqueueEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	mockPub := &mockContextPublisher{}
	txRunner := &publisherInjectingTxRunner{pub: mockPub}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), txRunner)

	updated, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayNameOverridden: ptr(true),
	})
	require.NoError(t, err)
	assert.True(t, updated.DisplayNameOverridden, "override flag must still be persisted")
	assert.Equal(t, 0, mockPub.calls, "no event may be published when changed_fields would be empty")
}

// TestBatchGetUsers_CorruptCachePartial covers the decode-error-fallback branch
// inside BatchGetUsers (corrupt JSON in cache → append to missIDs).
func TestBatchGetUsers_CorruptCachePartial(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	id1, id2 := uuid.New(), uuid.New()

	repo := newFakeUserRepo()
	repo.users[id1] = fixtures.NewUser(tenantID, id1)
	repo.users[id2] = fixtures.NewUser(tenantID, id2)
	cache := fixtures.NewMockCache()

	// Store bad JSON for id1 — decode will fail, id1 must be re-fetched from DB
	_ = cache.Set(context.Background(), cache.UserKey(tenantID, id1), []byte("not-json"), time.Minute)

	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, cache, &fixtures.FakeTxRunner{})
	users, err := svc.BatchGetUsers(context.Background(), tenantID, []uuid.UUID{id1, id2})
	require.NoError(t, err)
	assert.Len(t, users, 2, "both users must be returned even when cache for id1 is corrupt")
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type mockContextPublisher struct {
	calls int
}

func (m *mockContextPublisher) EnqueueCtx(_ context.Context, _ *domain.DomainEvent) error {
	m.calls++
	return nil
}

// publisherInjectingTxRunner runs fn in a context that carries a ContextEventPublisher,
// exercising the EventPublisherFromContext branch in UpdateUser.
type publisherInjectingTxRunner struct {
	pub port.ContextEventPublisher
}

func (r *publisherInjectingTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	ctx = port.WithEventPublisher(ctx, r.pub)
	return fn(ctx)
}

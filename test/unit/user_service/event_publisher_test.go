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

// TestUpdateUser_PhoneOnly_EventPayloadOmitsEmail verifies LLD PII-minimization
// (asyncapi UserUpdatedPayload — Email present ONLY when email changed): a PATCH
// touching phone must NOT leak the user's email into the wire event. changed_fields
// must contain "phone" only, and payload.Email must be nil.
func TestUpdateUser_PhoneOnly_EventPayloadOmitsEmail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	email := "alice@example.com"
	u.Email = &email
	repo.users[userID] = u

	captor := &captureContextPublisher{}
	txRunner := &publisherInjectingTxRunner{pub: captor}
	svc := service.NewUserService(repo, fixtures.NewFakeAvailabilityRepo(), nil, fixtures.NewMockCache(), txRunner)

	phone := "+12125551234"
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Phone: &phone,
	})
	require.NoError(t, err)

	require.NotNil(t, captor.last, "an event must be published")
	assert.Equal(t, domain.EventUserUpdated, captor.last.Type)
	payload, ok := captor.last.Data.(domain.UserUpdatedPayload)
	require.True(t, ok, "event data must be UserUpdatedPayload, got %T", captor.last.Data)
	assert.ElementsMatch(t, []string{domain.FieldPhone}, payload.ChangedFields,
		"changed_fields must contain only 'phone' — no other fields leaked")
	assert.Nil(t, payload.Email,
		"PII minimization: Email must be omitted when email did not change (LLD §5.4, asyncapi UserUpdatedPayload)")
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type mockContextPublisher struct {
	calls int
}

func (m *mockContextPublisher) EnqueueCtx(_ context.Context, _ *domain.DomainEvent) error {
	m.calls++
	return nil
}

// captureContextPublisher captures the last enqueued event so tests can assert
// on payload shape (not just call count).
type captureContextPublisher struct {
	last *domain.DomainEvent
}

func (c *captureContextPublisher) EnqueueCtx(_ context.Context, e *domain.DomainEvent) error {
	c.last = e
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

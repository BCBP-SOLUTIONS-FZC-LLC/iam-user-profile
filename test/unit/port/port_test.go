package port_test

import (
	"context"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── EventPublisherFromContext / WithEventPublisher ────────────────────────────

func TestEventPublisherFromContext_AbsentReturnsNotOK(t *testing.T) {
	_, ok := port.EventPublisherFromContext(context.Background())
	assert.False(t, ok)
}

func TestWithEventPublisher_RoundTrip(t *testing.T) {
	pub := &mockPublisher{}
	ctx := port.WithEventPublisher(context.Background(), pub)

	got, ok := port.EventPublisherFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, pub, got)
}

func TestWithEventPublisher_NilValue(t *testing.T) {
	ctx := port.WithEventPublisher(context.Background(), nil)
	// nil interface value — ok is false because typed nil fails the assertion
	_, ok := port.EventPublisherFromContext(ctx)
	assert.False(t, ok)
}

// ── mockPublisher ─────────────────────────────────────────────────────────────

type mockPublisher struct{}

func (m *mockPublisher) EnqueueCtx(_ context.Context, _ *domain.DomainEvent) error { return nil }

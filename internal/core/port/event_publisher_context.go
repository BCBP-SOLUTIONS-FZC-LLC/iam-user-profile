package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
)

// contextPublisherKey is the key used to store a context-aware publisher.
type contextPublisherKey struct{}

// ContextEventPublisher is a simpler in-context publisher that doesn't need pgx.Tx directly.
type ContextEventPublisher interface {
	EnqueueCtx(ctx context.Context, event *domain.DomainEvent) error
}

func EventPublisherFromContext(ctx context.Context) (ContextEventPublisher, bool) {
	p, ok := ctx.Value(contextPublisherKey{}).(ContextEventPublisher)
	return p, ok
}

func WithEventPublisher(ctx context.Context, p ContextEventPublisher) context.Context {
	return context.WithValue(ctx, contextPublisherKey{}, p)
}

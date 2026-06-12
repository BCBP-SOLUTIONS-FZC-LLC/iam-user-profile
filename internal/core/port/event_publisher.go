package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/jackc/pgx/v5"
)

// EventPublisher enqueues events into the transactional outbox (same DB tx).
type EventPublisher interface {
	Enqueue(ctx context.Context, tx pgx.Tx, event *domain.DomainEvent) error
}

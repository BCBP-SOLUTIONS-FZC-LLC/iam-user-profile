package port

import "context"

// TxRunner is the seam services use to run business writes and event
// enqueues atomically. The concrete implementation is `postgres.TxRunner`,
// which opens a pgcommon transaction, attaches it to ctx via
// pkg/txcontext.WithTx for repositories and EventPublisher.Enqueue, and
// commits both together.
//
// Services depend on this port; they never touch pgx or pgcommon directly.
// Repositories participating in the tx read ctx via `postgres.withPool`
// (which calls txcontext.TxFromContext) so a write inside RunInTx joins the
// same transaction.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

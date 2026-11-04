// Package txcontext provides context helpers for carrying an active database
// transaction (pgcommon.Tx) across service and adapter boundaries without
// requiring the core port layer to import pgx or pgcommon directly.
//
// Usage: postgres.TxRunner stores the transaction with WithTx; both the
// postgres repository helpers and eventbus.Publisher.Enqueue retrieve it
// with TxFromContext so they can join the same atomic unit of work.
//
// Both adapters import this package rather than each other, which satisfies
// the go-arch-lint rule that adapters_outbound components may not depend on
// each other.
package txcontext

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

type txKey struct{}

// WithTx stores tx in ctx so repository helpers and EventPublisher.Enqueue
// can join the same pgcommon transaction. Called only by
// postgres.TxRunner.RunInTx — the single entry point for transaction creation.
func WithTx(ctx context.Context, tx pgcommon.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

// TxFromContext retrieves the active pgcommon.Tx set by WithTx, if any.
// Called by eventbus.Publisher to enqueue into the ambient transaction, and
// by postgres.withPool to join an existing transaction instead of opening a
// new one.
func TxFromContext(ctx context.Context) (pgcommon.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgcommon.Tx)
	return tx, ok
}

package service

import (
	"context"
	"errors"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
)

// SignatureErasureService reconciles GDPR signature-erasure state (LLD §8.7 K2).
// A SoftDelete flips users.signature_erasure_pending to true; this service:
//  1. Enumerates the pending set (bypasses RLS via the sysPool user_repo owns).
//  2. For each row, deletes every version + delete marker of the S3 object.
//  3. Clears signature_erasure_pending only after S3 deletion succeeds.
//
// Failures on individual rows are logged and counted (via metrics.SignatureErasureFailed)
// but do not abort the batch — the row remains pending and will be retried on the
// next tick.
type SignatureErasureService struct {
	users port.UserRepository
	store port.ObjectStore
}

func NewSignatureErasureService(users port.UserRepository, store port.ObjectStore) *SignatureErasureService {
	return &SignatureErasureService{users: users, store: store}
}

// ErasureResult reports how many rows were processed, how many failed, and
// a per-reason failure breakdown so the caller can emit the LLD §11.2 K2
// error_reason-labelled counter (list_error, delete_primary, delete_replica,
// clear_flag). Callers set the Prometheus counter from FailuresByReason
// rather than a scalar Failed count.
type ErasureResult struct {
	Attempted         int
	Cleared           int
	Failed            int
	FailuresByReason  map[string]int
	ListErrorOccurred bool // true when ListSignatureErasurePending itself failed
}

// Reconcile scans up to `batchSize` pending users and attempts erasure for each.
// The users repository owns the SELECT (RLS bypass); this service just walks
// the list. Returns the aggregate result plus the first error encountered.
func (s *SignatureErasureService) Reconcile(ctx context.Context, batchSize int) (ErasureResult, error) {
	if s.store == nil {
		return ErasureResult{FailuresByReason: map[string]int{}}, errors.New("signature erasure reconciler: object store is nil")
	}
	pending, err := s.users.ListSignatureErasurePending(ctx, batchSize)
	if err != nil {
		return ErasureResult{
			FailuresByReason:  map[string]int{"list_error": 1},
			ListErrorOccurred: true,
		}, err
	}

	res := ErasureResult{Attempted: len(pending), FailuresByReason: map[string]int{}}
	var firstErr error
	for _, p := range pending {
		if reason, err := s.eraseOne(ctx, p); err != nil {
			res.Failed++
			res.FailuresByReason[reason]++
			logCtx(ctx).Warn("signature erasure failed",
				"tenant_id", p.TenantID, "user_id", p.UserID,
				"object_key", p.SignatureKey, "error_reason", reason, "error", err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		res.Cleared++
	}
	return res, firstErr
}

// eraseOne runs the two-step erasure for one row and returns an error-reason
// tag alongside the error so the caller can emit the right counter label.
// Reasons:
//   - "delete_primary"  — DeleteAllVersions failed on the primary bucket
//     (or the replica; the object-store wraps replica errors with the same
//     failure type — the log message still distinguishes them via the wrapped
//     "replica bucket %q:" prefix from s3.ObjectStore.DeleteAllVersions).
//   - "clear_flag"      — the S3 delete succeeded but the DB flag update failed.
func (s *SignatureErasureService) eraseOne(ctx context.Context, p port.PendingErasure) (string, error) {
	// SignatureKey can be empty if the user was flagged before this migration
	// landed (defensive; SoftDelete only flips the flag when key was non-empty).
	if p.SignatureKey != "" {
		if err := s.store.DeleteAllVersions(ctx, p.SignatureKey); err != nil {
			// The s3 adapter prefixes replica failures with "replica bucket";
			// look for that so operators can distinguish the two paths.
			if strings.Contains(err.Error(), "replica bucket") {
				return "delete_replica", err
			}
			return "delete_primary", err
		}
	}
	if err := s.users.ClearSignatureErasurePending(ctx, p.TenantID, p.UserID); err != nil {
		return "clear_flag", err
	}
	return "", nil
}

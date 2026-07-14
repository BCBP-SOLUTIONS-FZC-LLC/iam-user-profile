package signature_erasure_service_test

// Coverage-closing tests for eraseOne error_reason classification per LLD
// §11.2 K2. The reconciler must be able to distinguish four failure kinds:
// list_error, delete_primary, delete_replica, clear_flag.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A replica-side DeleteAllVersions error must be classified as
// "delete_replica" per s3.ObjectStore's "replica bucket %q:" wrap prefix.
func TestReconcile_DeleteReplicaFails_ClassifiedAsDeleteReplica(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pending := port.PendingErasure{TenantID: tenantID, UserID: userID, SignatureKey: "t/u/signature"}
	repo := newRepo(pending)
	store := newStore()
	// The typed sentinel port.ErrReplicaBucket is what the s3 adapter now
	// wraps its replica-side failures with; errors.Is classifies the failure.
	store.failFor["t/u/signature"] = fmt.Errorf("%w (bucket=%q): simulated", port.ErrReplicaBucket, "b")

	svc := service.NewSignatureErasureService(repo, store)
	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Equal(t, 1, res.Attempted)
	assert.Zero(t, res.Cleared)
	assert.Equal(t, 1, res.Failed)
	assert.Equal(t, 1, res.FailuresByReason["delete_replica"])
	assert.Zero(t, res.FailuresByReason["delete_primary"])
}

// A ClearSignatureErasurePending failure after a successful S3 delete must
// classify as "clear_flag" — the S3 side is done but the DB flag is still on,
// so the reconciler will retry on the next tick and might race the metric.
func TestReconcile_ClearFlagFails_ClassifiedAsClearFlag(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pending := port.PendingErasure{TenantID: tenantID, UserID: userID, SignatureKey: "t/u/signature"}
	repo := newRepo(pending)
	repo.clearErr = errors.New("db down")
	store := newStore()

	svc := service.NewSignatureErasureService(repo, store)
	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.Equal(t, 1, res.Attempted)
	assert.Zero(t, res.Cleared)
	assert.Equal(t, 1, res.Failed)
	assert.Equal(t, 1, res.FailuresByReason["clear_flag"])
	assert.Zero(t, res.FailuresByReason["delete_primary"])
	assert.Zero(t, res.FailuresByReason["delete_replica"])
}

// ListSignatureErasurePending failure classifies as "list_error" and
// short-circuits the whole reconcile pass.
func TestReconcile_ListFails_ClassifiedAsListError(t *testing.T) {
	t.Parallel()
	repo := newRepo()
	repo.listErr = errors.New("db unreachable")
	store := newStore()

	svc := service.NewSignatureErasureService(repo, store)
	res, err := svc.Reconcile(context.Background(), 10)
	require.Error(t, err)
	assert.True(t, res.ListErrorOccurred)
	assert.Equal(t, 1, res.FailuresByReason["list_error"])
	assert.Zero(t, res.Attempted, "list failure ends the pass before any row is walked")
}

// A row with an empty SignatureKey must skip DeleteAllVersions entirely
// (defensive) and go straight to ClearSignatureErasurePending.
func TestReconcile_EmptySignatureKey_SkipsDeleteAndClears(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pending := port.PendingErasure{TenantID: tenantID, UserID: userID, SignatureKey: ""}
	repo := newRepo(pending)
	store := newStore()

	svc := service.NewSignatureErasureService(repo, store)
	res, err := svc.Reconcile(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Cleared, "no key → still clear the flag so the row leaves the pending set")
	assert.Empty(t, store.deletedKeys, "no key → no S3 delete call")
	assert.True(t, repo.cleared[userID])
}

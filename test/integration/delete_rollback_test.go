//go:build integration

package integration_test

// ORDER 2AE (workbook LLDv10-T-25 / LLDv10-T-26): the GDPR soft-delete is ONE
// transaction (LLD §4.2 J1, §8.7). If the inbound-delegate sweep
// (ClearInboundDelegates) or one of its UserAvailabilityChanged enqueues fails,
// the whole delete must roll back on a REAL Postgres transaction: the user row
// stays live, no outbox row survives, the delegator keeps its pointer, and
// DELETE /internal/users/:id answers 500.
//
// Faults are injected with test-only decorators around the real repository and
// the real outbox publisher; production code is not changed. Each test ends
// with a positive control (same data, fault switched off) that must commit.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// failingClearAvailRepo is the real AvailabilityRepository with
// ClearInboundDelegates failing while fail is set.
type failingClearAvailRepo struct {
	*pgadapter.AvailabilityRepository
	fail  bool
	calls int
}

func (r *failingClearAvailRepo) ClearInboundDelegates(ctx context.Context, tenantID, targetUserID uuid.UUID) ([]*domain.Availability, error) {
	r.calls++
	if r.fail {
		return nil, errors.New("injected: clear inbound delegates failed")
	}
	return r.AvailabilityRepository.ClearInboundDelegates(ctx, tenantID, targetUserID)
}

// failingAvailEventPublisher is the real outbox publisher with the sweep's
// UserAvailabilityChanged enqueue failing while fail is set. UserDeleted and
// UserStatusChanged are written to outbox_events first, in the same tx.
type failingAvailEventPublisher struct {
	*fixtures.OutboxPublisher
	fail          bool
	failedEnqueue int
}

func (p *failingAvailEventPublisher) Enqueue(ctx context.Context, event *domain.DomainEvent) error {
	if p.fail && event.Type == domain.EventUserAvailabilityChanged {
		p.failedEnqueue++
		return errors.New("injected: outbox enqueue failed")
	}
	return p.OutboxPublisher.Enqueue(ctx, event)
}

type rollbackNopLogger struct{}

func (rollbackNopLogger) Debug(string, map[string]any) {}
func (rollbackNopLogger) Info(string, map[string]any)  {}
func (rollbackNopLogger) Warn(string, map[string]any)  {}
func (rollbackNopLogger) Error(string, map[string]any) {}

var _ port.Logger = rollbackNopLogger{}

// deleteFixture seeds a target user and a delegator whose OOO availability
// points at the target (the J1 sweep's input).
type deleteFixture struct {
	tenantID, target, delegator uuid.UUID
}

func seedDeleteFixture(ctx context.Context, t *testing.T, rawPool *dbseed.Pool) deleteFixture {
	t.Helper()
	f := deleteFixture{tenantID: uuid.New(), target: uuid.New(), delegator: uuid.New()}
	seedUser(ctx, t, rawPool, f.tenantID, f.target, "target-"+f.target.String()[:8]+"@example.com")
	seedUser(ctx, t, rawPool, f.tenantID, f.delegator, "delegator-"+f.delegator.String()[:8]+"@example.com")
	from := time.Now().UTC().Add(-time.Hour)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until, delegate_user_id)
		VALUES ($1, $2, 'ooo', $3, $4, $5)`,
		f.delegator, f.tenantID, from, from.Add(72*time.Hour), f.target)
	require.NoError(t, err)
	return f
}

// dbState is what a rollback must leave untouched, read as superuser (no RLS).
type dbState struct {
	targetStatus  string
	targetDeleted bool
	outboxRows    int
	delegatePtr   *uuid.UUID
}

func readDBState(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, f deleteFixture) dbState {
	t.Helper()
	var s dbState
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT status::text, deleted_at IS NOT NULL FROM users WHERE id = $1 AND tenant_id = $2`,
		f.target, f.tenantID).Scan(&s.targetStatus, &s.targetDeleted))
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&s.outboxRows))
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT delegate_user_id FROM user_availability WHERE user_id = $1 AND tenant_id = $2`,
		f.delegator, f.tenantID).Scan(&s.delegatePtr))
	return s
}

func outboxEventTypes(ctx context.Context, t *testing.T, rawPool *dbseed.Pool) []string {
	t.Helper()
	rows, err := rawPool.Query(ctx, `SELECT event_type FROM outbox_events ORDER BY created_at, id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var et string
		require.NoError(t, rows.Scan(&et))
		out = append(out, et)
	}
	require.NoError(t, rows.Err())
	return out
}

// deleteViaHTTP sends DELETE /internal/users/:id through the real handler as
// the iam-system caller, with the tenant GUCs the RLS-enforced app pool needs.
func deleteViaHTTP(ctx context.Context, t *testing.T, h *inboundhttp.InternalHandler, f deleteFixture) *httptest.ResponseRecorder {
	t.Helper()
	r := gin.New()
	r.DELETE("/internal/users/:id", h.DeleteUser)
	reqCtx := fixtures.WithGUC(ctx, fixtures.NewRC(f.tenantID, uuid.Nil, "iam-system"))
	req := httptest.NewRequestWithContext(reqCtx, http.MethodDelete, "/internal/users/"+f.target.String(), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertRolledBack(t *testing.T, before, after dbState) {
	t.Helper()
	assert.Equal(t, "active", after.targetStatus, "user row not soft-deleted")
	assert.False(t, after.targetDeleted, "deleted_at not set")
	assert.Equal(t, 0, after.outboxRows, "no outbox row survives the rollback")
	require.NotNil(t, after.delegatePtr, "delegator pointer not cleared")
	assert.Equal(t, *before.delegatePtr, *after.delegatePtr)
}

func assertCommitted(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, after dbState) {
	t.Helper()
	assert.Equal(t, "deleted", after.targetStatus, "control: user soft-deleted")
	assert.True(t, after.targetDeleted, "control: deleted_at set")
	assert.Nil(t, after.delegatePtr, "control: delegator pointer cleared")
	assert.ElementsMatch(t,
		[]string{domain.EventUserDeleted, domain.EventUserStatusChanged, domain.EventUserAvailabilityChanged},
		outboxEventTypes(ctx, t, rawPool), "control: all three events committed with the delete")
}

// LLDv10-T-25: ClearInboundDelegates fails → the whole delete rolls back.
func TestSoftDelete_T25_ClearInboundDelegatesError_RollsBackWholeDelete(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()
	f := seedDeleteFixture(ctx, t, rawPool)

	availRepo := &failingClearAvailRepo{AvailabilityRepository: pgadapter.NewAvailabilityRepository(pool), fail: true}
	provSvc := service.NewProvisioningService(pgadapter.NewUserRepository(pool), availRepo,
		pgadapter.NewPreferencesRepository(pool), fixtures.NewMockCache(), nil,
		pgadapter.NewTxRunner(pool, fixtures.NewOutboxPublisher("iam-user-profile")))
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), rollbackNopLogger{})

	before := readDBState(ctx, t, rawPool, f)
	require.NotNil(t, before.delegatePtr)
	require.Equal(t, f.target, *before.delegatePtr)

	w := deleteViaHTTP(ctx, t, h, f)
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"errorCode":"INTERNAL_ERROR"`)
	assert.Equal(t, 1, availRepo.calls, "the sweep ran inside the delete")
	assertRolledBack(t, before, readDBState(ctx, t, rawPool, f))

	// Positive control: same data, no fault → the delete commits.
	availRepo.fail = false
	w = deleteViaHTTP(ctx, t, h, f)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertCommitted(ctx, t, rawPool, readDBState(ctx, t, rawPool, f))
}

// LLDv10-T-26: the sweep's UserAvailabilityChanged enqueue fails → the whole
// delete rolls back, including the UserDeleted/UserStatusChanged outbox rows
// already written earlier in the same transaction.
func TestSoftDelete_T26_SweepEnqueueError_RollsBackWholeDelete(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()
	f := seedDeleteFixture(ctx, t, rawPool)

	pub := &failingAvailEventPublisher{OutboxPublisher: fixtures.NewOutboxPublisher("iam-user-profile"), fail: true}
	provSvc := service.NewProvisioningService(pgadapter.NewUserRepository(pool), pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool), fixtures.NewMockCache(), nil,
		pgadapter.NewTxRunner(pool, pub))
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), rollbackNopLogger{})

	before := readDBState(ctx, t, rawPool, f)
	require.NotNil(t, before.delegatePtr)

	w := deleteViaHTTP(ctx, t, h, f)
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"errorCode":"INTERNAL_ERROR"`)
	assert.Equal(t, 1, pub.failedEnqueue, "the sweep's enqueue was reached and failed")
	assertRolledBack(t, before, readDBState(ctx, t, rawPool, f))

	// Positive control: same data, no fault → the delete commits.
	pub.fail = false
	w = deleteViaHTTP(ctx, t, h, f)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertCommitted(ctx, t, rawPool, readDBState(ctx, t, rawPool, f))
}

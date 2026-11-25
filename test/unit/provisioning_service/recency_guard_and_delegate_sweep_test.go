package provisioning_service_test

// LLD v10 tests — recency guard (§8.8.16 / C12), inbound delegate sweep
// (§8.7 / §8.8.16 / C5+C9), signature_erasure_pending marker (§8.7 / C10).
//
// These exercise the ProvisioningService entry points that gained new
// behaviour in the v10 alignment. Each test case corresponds to a row in the
// spreadsheet's 10-July-2026 sheet.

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

// ── recency-guard fixture ─────────────────────────────────────────────────────

// touchRecordingRepo is fakeUserRepo enhanced to record TouchLastIdpSync calls
// (the guard applies event_time in the same tx; the test verifies the
// timestamp is stamped only on the apply path, not on the skip path).
type touchRecordingRepo struct {
	*fakeUserRepo
	touchedAt *time.Time
}

func (r *touchRecordingRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, at time.Time) error {
	t := at
	r.touchedAt = &t
	return nil
}

func newRecordingRepo(users map[uuid.UUID]*domain.User) *touchRecordingRepo {
	return &touchRecordingRepo{fakeUserRepo: &fakeUserRepo{users: users}}
}

// ── LLD-v10 T-01: recency guard skips stale IdP webhook ──────────────────────

func TestPatchIdentity_RecencyGuard_SkipsStale(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	high := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	u := fixtures.NewUser(tenantID, userID)
	u.LastIdpSyncAt = &high

	repo := newRecordingRepo(map[uuid.UUID]*domain.User{userID: u})
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	stale := high.Add(-1 * time.Minute)
	newEmail := "stale@example.com"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:    userID,
		TenantID:  tenantID,
		Email:     &newEmail,
		EventTime: &stale,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.Skipped, "stale event_time must skip")
	assert.Empty(t, pub.Events(), "no UserUpdated must be emitted on skip")
	assert.Nil(t, repo.touchedAt, "TouchLastIdpSync must not fire on skip")
}

// ── LLD-v10 T-02: recency guard applies newer IdP webhook ────────────────────

func TestPatchIdentity_RecencyGuard_AppliesNewer(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	low := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	u := fixtures.NewUser(tenantID, userID)
	u.LastIdpSyncAt = &low

	repo := newRecordingRepo(map[uuid.UUID]*domain.User{userID: u})
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	fresh := low.Add(1 * time.Minute)
	newEmail := "fresh@example.com"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:    userID,
		TenantID:  tenantID,
		Email:     &newEmail,
		EventTime: &fresh,
	})
	require.NoError(t, err)
	require.False(t, res.Skipped, "fresh event_time must apply")
	// PatchIdentity folds last_idp_sync_at into the Update statement when
	// identity fields also change (avoids double touch_row bumps), so the
	// advance is observable on the returned user rather than via a separate
	// TouchLastIdpSync call. Check outcome, not implementation.
	require.NotNil(t, res.User.LastIdpSyncAt, "last_idp_sync_at must be advanced")
	assert.True(t, res.User.LastIdpSyncAt.Equal(fresh), "advanced value must equal input event_time")
}

// ── LLD-v10 T-03: recency guard on first IdP webhook (NULL last_idp_sync_at) ─

func TestPatchIdentity_RecencyGuard_FirstEventApplies(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	// User has never received an IdP-sourced patch — last_idp_sync_at is NULL.
	u := fixtures.NewUser(tenantID, userID)
	require.Nil(t, u.LastIdpSyncAt, "fresh fixture must start with NULL last_idp_sync_at")

	repo := newRecordingRepo(map[uuid.UUID]*domain.User{userID: u})
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)

	first := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	name := "First Name"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    tenantID,
		DisplayName: &name,
		EventTime:   &first,
	})
	require.NoError(t, err)
	assert.False(t, res.Skipped)
	// See T-02 note: last_idp_sync_at is folded into Update when identity
	// fields change; observe the outcome on the returned user object.
	require.NotNil(t, res.User.LastIdpSyncAt)
	assert.True(t, res.User.LastIdpSyncAt.Equal(first))
}

// ── LLD-v10 T-04: recency guard replay of exact event_time is a skip ─────────

func TestPatchIdentity_RecencyGuard_ExactReplayIsSkip(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	same := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	u := fixtures.NewUser(tenantID, userID)
	u.LastIdpSyncAt = &same

	repo := newRecordingRepo(map[uuid.UUID]*domain.User{userID: u})
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	newEmail := "replay@example.com"
	res, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:    userID,
		TenantID:  tenantID,
		Email:     &newEmail,
		EventTime: &same,
	})
	require.NoError(t, err)
	assert.True(t, res.Skipped, "exact replay (event_time == last_idp_sync_at) must skip")
	assert.Empty(t, pub.Events())
}

// ── LLD-v10 T-05: inbound delegate sweep on SoftDelete ───────────────────────

func TestSoftDelete_SweepsInboundDelegates(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	delegatorA := uuid.New()
	delegatorB := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegatorA] = &domain.Availability{
		UserID: delegatorA, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &target,
	}
	availRepo.Avails[delegatorB] = &domain.Availability{
		UserID: delegatorB, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &target,
	}

	// Also add an unrelated delegator whose pointer targets a different user —
	// must NOT be touched.
	unrelatedDelegator := uuid.New()
	unrelatedTarget := uuid.New()
	availRepo.Avails[unrelatedDelegator] = &domain.Availability{
		UserID: unrelatedDelegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &unrelatedTarget,
	}

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, target))

	assert.Nil(t, availRepo.Avails[delegatorA].DelegateUserID, "delegator A's pointer must be cleared")
	assert.Nil(t, availRepo.Avails[delegatorB].DelegateUserID, "delegator B's pointer must be cleared")
	require.NotNil(t, availRepo.Avails[unrelatedDelegator].DelegateUserID)
	assert.Equal(t, unrelatedTarget, *availRepo.Avails[unrelatedDelegator].DelegateUserID,
		"pointers targeting a different user must be untouched")
}

// ── LLD-v10 T-06: inbound delegate sweep on status→disabled ──────────────────

func TestPatchIdentity_StatusToDisabled_SweepsInboundDelegates(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	delegator := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{
		UserID: delegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &target,
	}

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)

	disabled := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID:   target,
		TenantID: tenantID,
		Status:   &disabled,
	})
	require.NoError(t, err)
	assert.Nil(t, availRepo.Avails[delegator].DelegateUserID,
		"transitioning to `disabled` must sweep inbound delegate pointers per LLD §8.8.16 K1")
}

// ── LLD-v10 T-07: status→disabled emits UserAvailabilityChanged per delegator ─

func TestPatchIdentity_StatusToDisabled_EmitsPerDelegatorEvent(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()
	delegator := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{
		UserID: delegator, TenantID: tenantID,
		Status: domain.AvailabilityOOO, DelegateUserID: &target,
	}

	// Inject the publisher into the OUTER context so the post-commit sweep
	// (which uses the outer ctx, not the tx ctx) sees it. In production the
	// GUC bridge middleware wires this into every request context.
	pub := fixtures.NewMockEventPublisher()
	ctx := port.WithEventPublisher(context.Background(), pub)

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	disabled := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(ctx, service.PatchIdentityInput{
		UserID: target, TenantID: tenantID, Status: &disabled,
	})
	require.NoError(t, err)

	// One UserUpdated (status change) + one UserAvailabilityChanged (delegator sweep).
	types := map[string]int{}
	var sweepEvent *domain.DomainEvent
	for _, e := range pub.Events() {
		types[e.Type]++
		if e.Type == domain.EventUserAvailabilityChanged {
			sweepEvent = e
		}
	}
	assert.Equal(t, 1, types[domain.EventUserUpdated])
	require.Equal(t, 1, types[domain.EventUserAvailabilityChanged],
		"sweep must emit UserAvailabilityChanged for each affected delegator")

	// Bug 2 regression: the sweep event must carry the delegator's ACTUAL
	// availability status (seeded 'ooo' above) — not a synthetic 'available'
	// built without reading the row. An OOO delegator whose delegate was
	// just disabled is still OOO; only their delegate pointer changed.
	require.NotNil(t, sweepEvent)
	payload, ok := sweepEvent.Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok, "expected UserAvailabilityChangedPayload, got %T", sweepEvent.Data)
	assert.Equal(t, domain.AvailabilityOOO, payload.Status,
		"delegator's event must report their real status, not a hardcoded 'available' (Bug 2)")
	assert.Nil(t, payload.DelegateUserID, "delegate pointer must be cleared in the event")
}

// ── Bug 2 regression: sweep event reflects actual availability, not a
// hardcoded 'available' ─────────────────────────────────────────────────────

// TestPatchIdentity_StatusToDisabled_SweepEventReflectsActualOOOWindow
// exercises the exact scenario from the bug report: Sharmila is OOO with a
// delegate (Priya); when Priya is disabled, the sweep must clear Priya as
// Sharmila's delegate but the emitted UserAvailabilityChanged for Sharmila
// must still say status=ooo with her real ooo_from/ooo_until — not
// status=available with no window, which would incorrectly tell downstream
// consumers (Workflow, dashboards) that Sharmila has returned.
func TestPatchIdentity_StatusToDisabled_SweepEventReflectsActualOOOWindow(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	priya := uuid.New() // the delegate being disabled
	sharmila := uuid.New()
	oooFrom := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	oooUntil := time.Date(2026, 9, 13, 0, 0, 0, 0, time.UTC)

	repo := newFakeUserRepo()
	repo.users[priya] = fixtures.NewUser(tenantID, priya)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[sharmila] = &domain.Availability{
		UserID: sharmila, TenantID: tenantID,
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &oooFrom,
		OOOUntil:       &oooUntil,
		DelegateUserID: &priya,
	}

	pub := fixtures.NewMockEventPublisher()
	ctx := port.WithEventPublisher(context.Background(), pub)

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)

	disabled := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(ctx, service.PatchIdentityInput{
		UserID: priya, TenantID: tenantID, Status: &disabled,
	})
	require.NoError(t, err)

	assert.Nil(t, availRepo.Avails[sharmila].DelegateUserID, "Priya must be cleared as Sharmila's delegate")
	assert.Equal(t, domain.AvailabilityOOO, availRepo.Avails[sharmila].Status,
		"Sharmila's own status must be untouched by clearing her delegate")

	var sweepEvent *domain.DomainEvent
	for _, e := range pub.Events() {
		if e.Type == domain.EventUserAvailabilityChanged {
			sweepEvent = e
		}
	}
	require.NotNil(t, sweepEvent, "sweep must emit UserAvailabilityChanged for Sharmila")
	assert.Equal(t, sharmila, sweepEvent.UserID)
	payload, ok := sweepEvent.Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok, "expected UserAvailabilityChangedPayload, got %T", sweepEvent.Data)
	assert.Equal(t, domain.AvailabilityOOO, payload.Status, "must be 'ooo', not the bug's hardcoded 'available'")
	require.NotNil(t, payload.OooFrom)
	require.NotNil(t, payload.OooUntil)
	assert.True(t, oooFrom.Equal(*payload.OooFrom))
	assert.True(t, oooUntil.Equal(*payload.OooUntil))
	assert.Nil(t, payload.DelegateUserID)
}

// ── LLD-v10 T-08: empty sweep is a no-op (no dangling delegators) ────────────

func TestSoftDelete_NoInboundDelegates_NoSweepEvents(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	target := uuid.New()

	repo := newFakeUserRepo()
	repo.users[target] = fixtures.NewUser(tenantID, target)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	pub := fixtures.NewMockEventPublisher()
	ctx := port.WithEventPublisher(context.Background(), pub)

	svc := service.NewProvisioningService(
		repo, availRepo,
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub},
	)
	require.NoError(t, svc.SoftDelete(ctx, tenantID, target))

	// Only the UserDeleted event should be present — no availability-changed
	// entries when the delete graph is empty.
	types := map[string]int{}
	for _, e := range pub.Events() {
		types[e.Type]++
	}
	assert.Equal(t, 1, types[domain.EventUserDeleted])
	assert.Equal(t, 0, types[domain.EventUserAvailabilityChanged])
}

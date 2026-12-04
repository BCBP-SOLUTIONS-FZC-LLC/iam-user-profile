//go:build e2e

package e2e_test

import (
	"context"
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestE2E_UserLifecycle exercises the full provision → update → soft-delete
// flow using real repositories and a real Postgres container.
func TestE2E_UserLifecycle(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	txRunner := pgadapter.NewTxRunner(pool, nil)
	cache := fixtures.NewMockCache()

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)

	tenantID := uuid.New()
	userID := uuid.New()
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// ── 1. Provision ─────────────────────────────────────────────────────────
	u, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID:      userID,
		TenantID:    tenantID,
		Email:       "e2e-user@example.com",
		DisplayName: "E2E User",
		JobTitle:    "Tester",
	})
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.False(t, u.Provisional)
	assert.Equal(t, domain.UserStatusActive, u.Status)

	// ── 2. Update display name ────────────────────────────────────────────────
	updated, err := userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("E2E Updated"),
	})
	require.NoError(t, err)
	assert.Equal(t, "E2E Updated", updated.DisplayName)

	// ── 3. Optimistic lock: correct version succeeds ──────────────────────────
	currentVersion := updated.RecordVersion
	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		JobTitle:        strPtr("Senior Tester"),
		ExpectedVersion: &currentVersion,
	})
	require.NoError(t, err)

	// ── 4. Optimistic lock: stale version rejected ────────────────────────────
	staleVersion := currentVersion // already used above
	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName:     strPtr("Stale"),
		ExpectedVersion: &staleVersion,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrVersionConflict)

	// ── 5. Soft delete ────────────────────────────────────────────────────────
	err = provSvc.SoftDelete(appCtx, tenantID, userID)
	require.NoError(t, err)

	_, _, err = userSvc.GetUser(appCtx, tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound, "deleted user must not be visible")
}

// TestE2E_LLMContext_DeletedFlag soft-deletes a user through the real
// repositories and checks llm-context reports deleted=true on the scrubbed row.
func TestE2E_LLMContext_DeletedFlag(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	txRunner := pgadapter.NewTxRunner(pool, nil)

	// One shared cache: SoftDelete must evict the llm-context projection the
	// first read filled, as it does with the shared Valkey in production.
	cache := fixtures.NewMockCache()
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	llmSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)

	tenantID, userID := uuid.New(), uuid.New()
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	_, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "llm-del@example.com", DisplayName: "Live Name", JobTitle: "Engineer",
	})
	require.NoError(t, err)

	lc, err := llmSvc.GetLLMContext(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.False(t, lc.Deleted)
	assert.Equal(t, "Live Name", lc.DisplayName)

	require.NoError(t, provSvc.SoftDelete(appCtx, tenantID, userID))

	lc, err = llmSvc.GetLLMContext(appCtx, tenantID, userID)
	require.NoError(t, err, "llm-context returns the scrubbed row, not an error")
	assert.True(t, lc.Deleted)
	assert.Equal(t, "Deleted user", lc.DisplayName)
	assert.Empty(t, lc.JobTitle)
}

// TestE2E_RLSCrossTenantIsolation seeds two tenants' users and verifies each
// sees only its own data through the repositories.
func TestE2E_RLSCrossTenantIsolation(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	txRunner := pgadapter.NewTxRunner(pool, nil)
	cache := fixtures.NewMockCache()
	provSvc := service.NewProvisioningService(
		pgadapter.NewUserRepository(pool),
		pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool),
		cache, nil, txRunner)

	tenantA, tenantB := uuid.New(), uuid.New()
	userA1, userA2 := uuid.New(), uuid.New()
	userB1 := uuid.New()

	// Provision users in tenant A
	for _, id := range []uuid.UUID{userA1, userA2} {
		ctxA := fixtures.WithGUC(ctx, fixtures.NewRC(tenantA, id))
		_, err := provSvc.Provision(ctxA, service.ProvisionInput{
			UserID: id, TenantID: tenantA,
			Email: id.String()[:8] + "@tenant-a.com",
		})
		require.NoError(t, err)
	}

	// Provision user in tenant B
	ctxB1 := fixtures.WithGUC(ctx, fixtures.NewRC(tenantB, userB1))
	_, err := provSvc.Provision(ctxB1, service.ProvisionInput{
		UserID: userB1, TenantID: tenantB, Email: "b1@tenant-b.com",
	})
	require.NoError(t, err)

	userRepo := pgadapter.NewUserRepository(pool)

	// Tenant A can read its own user
	ctxA1 := fixtures.WithGUC(ctx, fixtures.NewRC(tenantA, userA1))
	u, err := userRepo.FindByID(ctxA1, tenantA, userA1)
	require.NoError(t, err)
	assert.Equal(t, userA1, u.ID)

	// Tenant A cannot read tenant B's user
	_, err = userRepo.FindByID(ctxA1, tenantA, userB1)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)

	// Tenant B cannot read tenant A's user
	_, err = userRepo.FindByID(ctxB1, tenantB, userA1)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)

	// Batch read in tenant A returns only tenant A users
	users, err := userRepo.FindManyByIDs(ctxA1, tenantA, []uuid.UUID{userA1, userA2, userB1})
	require.NoError(t, err)
	assert.Len(t, users, 2, "batch must return only tenant A users")
}

// TestE2E_PatchIdentity_OverrideFlags tests that override flags prevent
// IdP-driven PATCH from overwriting user-chosen values.
func TestE2E_PatchIdentity_OverrideFlags(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	cache := fixtures.NewMockCache()
	provSvc := service.NewProvisioningService(
		pgadapter.NewUserRepository(pool),
		pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool),
		cache, nil, txRunner)
	userSvc := service.NewUserService(
		pgadapter.NewUserRepository(pool), pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool), cache, txRunner,
	)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Provision
	_, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "override@example.com",
		DisplayName: "IdP Name",
	})
	require.NoError(t, err)

	// User customises and sets override flag
	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName:           strPtr("My Custom Name"),
		DisplayNameOverridden: boolPtr(true),
	})
	require.NoError(t, err)

	// IdP sends PATCH — must not overwrite overridden display name
	idpName := "IdP Updated"
	_, err = provSvc.PatchIdentity(appCtx, service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, DisplayName: &idpName,
	})
	require.NoError(t, err)

	u, _, err := userSvc.GetUser(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "My Custom Name", u.DisplayName, "override flag must protect user's custom name")
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

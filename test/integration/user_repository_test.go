//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserRepository_FindByID_Found(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "alice@example.com")
	repo := pgadapter.NewUserRepository(pool)

	u, err := repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, u.ID)
	assert.Equal(t, tenantID, u.TenantID)
	require.NotNil(t, u.Email)
	assert.Equal(t, "alice@example.com", *u.Email)
}

func TestUserRepository_FindByID_NotFound(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)

	_, err := repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)
}

func TestUserRepository_FindByID_ReturnsSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "deleted@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET status = 'deleted' WHERE id = $1`, userID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	u, err := repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, u.Status, "FindByID must return soft-deleted users with status:deleted (LLD §5.4)")
}

func TestUserRepository_FindManyByIDs(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	ids := make([]uuid.UUID, 3)
	for i := range ids {
		ids[i] = uuid.New()
		seedUser(ctx, t, rawPool, tenantID, ids[i], fmt.Sprintf("user%d@example.com", i))
	}

	repo := pgadapter.NewUserRepository(pool)
	users, err := repo.FindManyByIDs(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, ids[0])), tenantID, ids)
	require.NoError(t, err)
	assert.Len(t, users, 3)
}

func TestUserRepository_FindManyByIDs_IncludesSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	activeID := uuid.New()
	deletedID := uuid.New()
	seedUser(ctx, t, rawPool, tenantID, activeID, "active@example.com")
	seedUser(ctx, t, rawPool, tenantID, deletedID, "deleted@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET status = 'deleted' WHERE id = $1`, deletedID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	users, err := repo.FindManyByIDs(
		fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, activeID)),
		tenantID, []uuid.UUID{activeID, deletedID},
	)
	require.NoError(t, err)
	require.Len(t, users, 2, "batch must include soft-deleted users (callers need status:deleted, not a missing entry)")

	byID := make(map[uuid.UUID]*domain.User, 2)
	for _, u := range users {
		byID[u.ID] = u
	}
	assert.Equal(t, domain.UserStatusActive, byID[activeID].Status)
	assert.Equal(t, domain.UserStatusDeleted, byID[deletedID].Status)
}

func TestUserRepository_FindManyByIDs_PartialMatch(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	existingID := uuid.New()
	missingID := uuid.New()
	seedUser(ctx, t, rawPool, tenantID, existingID, "exists@example.com")

	repo := pgadapter.NewUserRepository(pool)
	users, err := repo.FindManyByIDs(
		fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, existingID)),
		tenantID, []uuid.UUID{existingID, missingID},
	)
	require.NoError(t, err)
	assert.Len(t, users, 1)
	assert.Equal(t, existingID, users[0].ID)
}

func TestUserRepository_Upsert_Create(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	now := time.Now().UTC()
	user := &domain.User{
		ID: userID, TenantID: tenantID, Email: fixtures.StrPtr("new@example.com"),
		DisplayName: "New User", Timezone: "UTC", Locale: "en-US",
		Status: domain.UserStatusActive, Credentials: map[string]string{},
		CreatedAt: now, UpdatedAt: now,
	}

	err := repo.Upsert(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), user)
	require.NoError(t, err)

	found, err := repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	require.NotNil(t, found.Email)
	assert.Equal(t, "new@example.com", *found.Email)
}

func TestUserRepository_Update_Success(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "upd@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	u, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)

	u.DisplayName = "Updated Name"
	err = repo.Update(appCtx, u, nil)
	require.NoError(t, err)

	updated, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "Updated Name", updated.DisplayName)
}

func TestUserRepository_Update_VersionConflict(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "ver@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	u, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)

	wrongVersion := u.RecordVersion + 99
	err = repo.Update(appCtx, u, &wrongVersion)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrVersionConflict)
}

func TestUserRepository_SoftDelete(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "del@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	err := repo.SoftDelete(appCtx, tenantID, userID)
	require.NoError(t, err)

	u, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, u.Status, "soft-deleted user must be returned with status:deleted")
}

// TestUserRepository_Update_BumpsRecordVersion verifies the touch_row DB trigger
// increments record_version exactly once per successful update that changes data.
func TestUserRepository_Update_BumpsRecordVersion(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "bump@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	before, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	require.EqualValues(t, 1, before.RecordVersion, "seed inserts record_version=1")

	before.DisplayName = "After Bump"
	err = repo.Update(appCtx, before, nil)
	require.NoError(t, err)

	after, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, after.RecordVersion, "touch_row trigger must increment record_version on update")
	assert.Equal(t, "After Bump", after.DisplayName)
}

// ── helpers ───────────────────────────────────────────────────────────────────

func seedUser(ctx context.Context, t *testing.T, rawPool *pgxpool.Pool, tenantID, userID uuid.UUID, email string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, email, now,
	)
	require.NoError(t, err)
}

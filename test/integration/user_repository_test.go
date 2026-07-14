//go:build integration

package integration_test

import (
	"context"
	"errors"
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

// LLD §8.7 (GDPR Art. 17): soft-deleted users must be invisible to normal
// APIs. FindByID filters `status <> 'deleted' AND deleted_at IS NULL` so
// callers cannot re-read scrubbed identities. The reconciler uses
// ListSignatureErasurePending which reads directly and is unaffected.
func TestUserRepository_FindByID_HidesSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "deleted@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`, userID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	_, err = repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.Error(t, err, "LLD §8.7: soft-deleted users must NOT be returned by FindByID")
	assert.ErrorIs(t, err, domain.ErrUserNotFound)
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

// LLD §8.7 + §5.4(2): FindManyByIDs filters out soft-deleted users. The
// batch endpoint places IDs that resolve to no visible row into the
// `missing[]` response array (handler-layer), which is how callers see that
// a previously-known ID is now scrubbed. The repo layer just enforces the
// GDPR invisibility contract.
func TestUserRepository_FindManyByIDs_HidesSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	activeID := uuid.New()
	deletedID := uuid.New()
	seedUser(ctx, t, rawPool, tenantID, activeID, "active@example.com")
	seedUser(ctx, t, rawPool, tenantID, deletedID, "deleted@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`, deletedID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	users, err := repo.FindManyByIDs(
		fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, activeID)),
		tenantID, []uuid.UUID{activeID, deletedID},
	)
	require.NoError(t, err)
	require.Len(t, users, 1, "LLD §8.7: soft-deleted users must be hidden; handler surfaces them via missing[]")
	assert.Equal(t, activeID, users[0].ID)
	assert.Equal(t, domain.UserStatusActive, users[0].Status)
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

// LLD §8.7: SoftDelete scrubs PII and marks status='deleted'. Post-delete
// reads must return ErrUserNotFound per the GDPR invisibility contract.
// Verify the row IS scrubbed by reading it back through the raw sysPool
// (which bypasses RLS + the deleted filter) — we want to confirm the write
// happened, not that it's visible via FindByID.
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

	// FindByID must NOT return the scrubbed row (LLD §8.7 invisibility).
	_, err = repo.FindByID(appCtx, tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)

	// Verify the underlying row was actually scrubbed and marked deleted.
	var status, email string
	var deletedAt *time.Time
	err = rawPool.QueryRow(ctx,
		`SELECT status, email, deleted_at FROM users WHERE id = $1 AND tenant_id = $2`,
		userID, tenantID,
	).Scan(&status, &email, &deletedAt)
	require.NoError(t, err)
	assert.Equal(t, "deleted", status)
	assert.Contains(t, email, "deleted+", "email must be scrubbed to deleted+id@invalid form")
	assert.NotNil(t, deletedAt)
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

func TestUserRepository_UpsertPrimaryEmail_SetsEmail(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Seed user without email
	seedUser(ctx, t, rawPool, tenantID, userID, "orig@example.com")

	err := repo.UpsertPrimaryEmail(appCtx, tenantID, userID, "new@example.com")
	require.NoError(t, err)

	// Verify the new primary email is stored in user_emails
	var count int
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT COUNT(*) FROM user_emails WHERE user_id=$1 AND tenant_id=$2 AND email=$3 AND is_primary=true AND deleted_at IS NULL`,
		userID, tenantID, "new@example.com",
	).Scan(&count))
	assert.Equal(t, 1, count, "new primary email must be inserted")
}

func TestUserRepository_Upsert_SetsCredentialsAsJSON(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	email := "creds@example.com"
	user := &domain.User{
		ID:          userID,
		TenantID:    tenantID,
		Email:       &email,
		DisplayName: "Creds User",
		Status:      domain.UserStatusActive,
		Credentials: map[string]string{"cert_pem": "CERT_DATA"},
	}
	require.NoError(t, repo.Upsert(appCtx, user))

	// Update credentials via Upsert (re-upsert with different creds)
	user.Credentials["new_key"] = "new_value"
	require.NoError(t, repo.Upsert(appCtx, user))

	found, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "new_value", found.Credentials["new_key"])
}

func TestUserRepository_Upsert_NilCredentials_DefaultsToEmpty(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	email := "nilcreds@example.com"
	user := &domain.User{
		ID:          userID,
		TenantID:    tenantID,
		Email:       &email,
		DisplayName: "Nil Creds User",
		Status:      domain.UserStatusActive,
		Credentials: nil, // nil → defaults to map[string]string{}
		Source:      "",  // empty → defaults to UserSourceLocal
	}
	require.NoError(t, repo.Upsert(appCtx, user))

	found, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.NotNil(t, found.Credentials, "credentials must not be nil after Upsert")
}

func TestUserRepository_Update_DeletedStatus_ReturnsError(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	seedUser(ctx, t, rawPool, tenantID, userID, "del@example.com")

	user, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	user.Status = domain.UserStatusDeleted // forbidden — use SoftDelete instead

	err = repo.Update(appCtx, user, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SoftDelete")
}

func TestUserRepository_FindManyByIDs_FiltersByTenant(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantA, tenantB := uuid.New(), uuid.New()
	userA := uuid.New()
	userB := uuid.New()
	repoA := pgadapter.NewUserRepository(pool)
	appCtxA := fixtures.WithGUC(ctx, fixtures.NewRC(tenantA, userA))
	appCtxB := fixtures.WithGUC(ctx, fixtures.NewRC(tenantB, userB))

	seedUser(ctx, t, rawPool, tenantA, userA, "a@example.com")
	seedUser(ctx, t, rawPool, tenantB, userB, "b@example.com")

	// Tenant A can only see its own users even when requesting Tenant B's ID
	users, err := repoA.FindManyByIDs(appCtxA, tenantA, []uuid.UUID{userA, userB})
	require.NoError(t, err)
	assert.Len(t, users, 1, "cross-tenant user must be filtered by RLS")
	assert.Equal(t, userA, users[0].ID)
	_ = appCtxB
}

// TestUserRepository_FindManyByIDs_EmptySlice_ReturnsEmpty covers the early-return
// path `return []*domain.User{}, nil` when the caller passes an empty IDs slice.
// No database round-trip should occur in this case.
func TestUserRepository_FindManyByIDs_EmptySlice_ReturnsEmpty(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	users, err := repo.FindManyByIDs(appCtx, tenantID, []uuid.UUID{})
	require.NoError(t, err)
	assert.Empty(t, users)
}

// TestUserRepository_Update_WithUsername_SetsUsername covers the
// `if user.Username != "" { usernameArg = &user.Username }` branch inside Update.
// When Username is non-empty the pointer must be populated so the DB column is updated.
func TestUserRepository_Update_WithUsername_SetsUsername(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "username@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	u, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)

	// Set a non-empty username — triggers the usernameArg branch.
	u.Username = "alice_123"
	u.DisplayName = "Alice"
	err = repo.Update(appCtx, u, nil)
	require.NoError(t, err)

	updated, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "alice_123", updated.Username)
}

// TestUserRepository_Update_UserNotFound_ReturnsNotFoundError covers the
// `return domain.NewError(ErrUserNotFound, "user not found or already deleted")` path.
// This fires when RowsAffected() == 0 and expectedVersion is nil — i.e. the WHERE
// clause matched no rows because the user ID simply does not exist in the tenant.
func TestUserRepository_Update_UserNotFound_ReturnsNotFoundError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// userID was never inserted — Update must surface ErrUserNotFound.
	user := &domain.User{
		ID:          uuid.New(), // deliberately unknown ID
		TenantID:    tenantID,
		DisplayName: "Ghost",
		Status:      domain.UserStatusActive,
		Credentials: map[string]string{},
	}
	err := repo.Update(appCtx, user, nil) // no expectedVersion
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

// TestUserRepository_Upsert_DuplicateEmail_ReturnsUserAlreadyExists covers the
// unique-violation branch in Upsert: when a second user is upserted with an email
// that already belongs to another active user in the same tenant, the adapter must
// map pgErr.Code == "23505" → domain.ErrUserAlreadyExists.
func TestUserRepository_Upsert_DuplicateEmail_ReturnsUserAlreadyExists(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	userA := uuid.New()
	userB := uuid.New()

	repoA := pgadapter.NewUserRepository(pool)
	appCtxA := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userA))

	sharedEmail := "shared-" + uuid.New().String()[:8] + "@example.com"

	// Insert the first user with the shared email.
	now := time.Now().UTC()
	user1 := &domain.User{
		ID:          userA,
		TenantID:    tenantID,
		Email:       &sharedEmail,
		DisplayName: "User A",
		Status:      domain.UserStatusActive,
		Credentials: map[string]string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	require.NoError(t, repoA.Upsert(appCtxA, user1))

	// Attempt to upsert a DIFFERENT user ID with the same email in the same tenant.
	// The partial unique index users_tenant_email_active_idx fires → pgErr.Code "23505".
	appCtxB := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userB))
	user2 := &domain.User{
		ID:          userB,
		TenantID:    tenantID,
		Email:       &sharedEmail, // same email — violates the unique index
		DisplayName: "User B",
		Status:      domain.UserStatusActive,
		Credentials: map[string]string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	err := pgadapter.NewUserRepository(pool).Upsert(appCtxB, user2)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserAlreadyExists),
		"duplicate active email within the same tenant must map to ErrUserAlreadyExists, got: %v", err)
}

// ── helpers ───────────────────────────────────────────────────────────────────

// TestUserRepository_FindManyByIDs_InvalidCredentialsJSON covers the
// `return err` inside the `for rows.Next()` loop in FindManyByIDs when
// scanUser fails to decode credentials JSON (non-object JSON string).
func TestUserRepository_FindManyByIDs_InvalidCredentialsJSON(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Insert a user with a JSON string (not object) in credentials — valid JSONB
	// but json.Unmarshal into map[string]string will fail.
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, credentials, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, '"not_an_object"'::jsonb, $4, $4)`,
		userID, tenantID, "badcreds@example.com", now,
	)
	require.NoError(t, err)

	// FindManyByIDs → rows.Next() → scanUser → json.Unmarshal(credJSON, &map) → error
	// wrapConnErr wraps the decode error as "dependency_unavailable: database unavailable"
	_, err = repo.FindManyByIDs(appCtx, tenantID, []uuid.UUID{userID})
	require.Error(t, err, "must fail when credentials is a JSON string not object")
}

// TestUserRepository_UpsertPrimaryEmail_UserEmailsTableMissing covers `return err`
// in UpsertPrimaryEmail when the first UPDATE on user_emails fails.
func TestUserRepository_UpsertPrimaryEmail_UserEmailsTableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Drop user_emails so the UPDATE inside UpsertPrimaryEmail fails.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS user_emails CASCADE`)
	require.NoError(t, err)

	// UpsertPrimaryEmail → tx.Exec(UPDATE user_emails...) → table missing → error
	err = repo.UpsertPrimaryEmail(appCtx, tenantID, userID, "new@example.com")
	require.Error(t, err, "must fail when user_emails table does not exist")
}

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

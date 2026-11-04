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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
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

// LLD §5.4: soft-deleted users ARE returned by FindByID with their scrubbed
// row so historical audit / assignee dashboards can render deleted users in
// a muted style. §8.7 mandates the PII scrub (email = 'deleted+<id>@invalid',
// display_name = 'Deleted user', etc.); this test asserts the read side of
// that contract. The reconciler uses a dedicated ListSignatureErasurePending
// read path on the BYPASSRLS sysPool and is unaffected by this behavior.
func TestUserRepository_FindByID_ReturnsSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "toscrub@example.com")

	// Use the real SoftDelete path so the scrub UPDATE (email sentinel,
	// display_name='Deleted user', PII nulled) actually runs.
	repo := pgadapter.NewUserRepository(pool)
	require.NoError(t, repo.SoftDelete(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID))

	u, err := repo.FindByID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err, "LLD §5.4: soft-deleted users MUST be returned")
	assert.Equal(t, userID, u.ID)
	assert.Equal(t, domain.UserStatusDeleted, u.Status)
	require.NotNil(t, u.Email)
	assert.Equal(t, "deleted+"+userID.String()+"@invalid", *u.Email,
		"LLD §8.7: email must be scrubbed to the deleted+<id>@invalid sentinel")
	assert.Equal(t, "Deleted user", u.DisplayName)
	assert.NotNil(t, u.DeletedAt, "deleted_at must be set")
}

// LLD §8.8.16 rev 0.49: Update's WHERE clause requires deleted_at IS NULL
// (mirroring Upsert's ON CONFLICT ... WHERE deleted_at IS NULL resurrection
// guard) so a soft-deleted row can never be reactivated by a reordered PATCH
// racing a concurrent SoftDelete between the caller's FindByID and Update.
func TestUserRepository_Update_RejectsAlreadyDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "toscrub@example.com")
	repo := pgadapter.NewUserRepository(pool)
	rc := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	require.NoError(t, repo.SoftDelete(rc, tenantID, userID))
	deleted, err := repo.FindByID(rc, tenantID, userID)
	require.NoError(t, err)

	deleted.Status = domain.UserStatusActive
	err = repo.Update(rc, deleted, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)

	// Row must still read back as deleted — Update must not have applied.
	u, err := repo.FindByID(rc, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDeleted, u.Status)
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

// LLD §5.4 (2) + §8.8.2: FindManyByIDs INCLUDES soft-deleted users with their
// scrubbed row. Only truly-absent IDs (foreign-tenant or never-existed) fall
// into the missing[] response array. Callers rely on this to distinguish
// "was deleted" (shows up with status:deleted) from "never existed".
func TestUserRepository_FindManyByIDs_IncludesSoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	activeID := uuid.New()
	deletedID := uuid.New()
	seedUser(ctx, t, rawPool, tenantID, activeID, "active@example.com")
	seedUser(ctx, t, rawPool, tenantID, deletedID, "toscrub@example.com")

	repo := pgadapter.NewUserRepository(pool)
	// Use the real SoftDelete path so the scrub UPDATE runs.
	require.NoError(t, repo.SoftDelete(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, deletedID)), tenantID, deletedID))

	users, err := repo.FindManyByIDs(
		fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, activeID)),
		tenantID, []uuid.UUID{activeID, deletedID},
	)
	require.NoError(t, err)
	require.Len(t, users, 2, "LLD §5.4: both active AND deleted users must be returned")

	byID := map[uuid.UUID]*domain.User{}
	for _, u := range users {
		byID[u.ID] = u
	}
	assert.Equal(t, domain.UserStatusActive, byID[activeID].Status)
	assert.Equal(t, domain.UserStatusDeleted, byID[deletedID].Status)
	require.NotNil(t, byID[deletedID].Email)
	assert.Equal(t, "deleted+"+deletedID.String()+"@invalid", *byID[deletedID].Email,
		"LLD §8.7: deleted user's email must be the scrubbed sentinel")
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

// TestUserRepository_SoftDelete_ScrubsAllPIIFields exhaustively verifies the
// LLD §8.7 (GDPR Art. 17) PII scrub. Every field carrying identifying data
// must be nulled/anonymized on the users row. Child rows in user_availability,
// user_llm_preferences, user_notification_preferences, and user_emails must
// be hard-deleted (line 518 of the LLD: those singleton-shadow tables carry
// no soft-delete semantics — a marker would mislead future readers).
//
// LLD §5.4: the scrubbed row IS returned by FindByID with status='deleted'
// (asserted in TestUserRepository_FindByID_ReturnsSoftDeletedUser). This
// test focuses on the DB-level completeness of the scrub write.
func TestUserRepository_SoftDelete_ScrubsAllPIIFields(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "toscrub@example.com")

	// Populate PII fields so the scrub has something to null.
	_, err := rawPool.Exec(ctx, `
		UPDATE users SET
			username = 'toscrub',
			display_name = 'To Scrub',
			display_name_overridden = true,
			job_title = 'Approver',
			job_title_overridden = true,
			phone = '+12125551234',
			signature_key = 'sig/toscrub',
			signature_image_hash = 'abcd1234',
			credentials = '{"department":"Engineering"}'::jsonb
		WHERE id = $1`, userID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	require.NoError(t, repo.SoftDelete(appCtx, tenantID, userID))

	// Exhaustive assertion on every PII column.
	var (
		status, displayName, timezone, locale string
		email                                 string
		username, jobTitle, phone             *string
		signatureKey, signatureImageHash      *string
		displayOverridden, jobOverridden      bool
		credentials                           string
		sigErasurePending                     bool
		deletedAt                             *time.Time
	)
	err = rawPool.QueryRow(ctx, `
		SELECT status, email, username, display_name, display_name_overridden,
		       job_title, job_title_overridden, timezone, locale, phone,
		       signature_key, signature_image_hash, credentials::text,
		       signature_erasure_pending, deleted_at
		FROM users WHERE id = $1 AND tenant_id = $2`, userID, tenantID,
	).Scan(&status, &email, &username, &displayName, &displayOverridden,
		&jobTitle, &jobOverridden, &timezone, &locale, &phone,
		&signatureKey, &signatureImageHash, &credentials, &sigErasurePending, &deletedAt,
	)
	require.NoError(t, err, "scrubbed row must still exist (soft-delete, not hard-delete)")

	assert.Equal(t, "deleted", status)
	assert.NotNil(t, deletedAt, "deleted_at must be set")

	// PII sentinels per LLD §8.7.
	assert.Equal(t, "deleted+"+userID.String()+"@invalid", email,
		"email sentinel — non-null so audit views distinguish scrubbed from empty-primary")
	assert.Equal(t, "Deleted user", displayName)
	assert.False(t, displayOverridden, "*_overridden flags reset — they reveal user customized their profile")
	assert.False(t, jobOverridden)

	// PII columns nulled.
	assert.Nil(t, username, "username must be NULL")
	assert.Nil(t, jobTitle, "job_title must be NULL (LLD §8.7: NULL, not empty string)")
	assert.Nil(t, phone, "phone must be NULL")
	// LLD §8.7 K2: signature_key + signature_image_hash are preserved past
	// SoftDelete so the erasure reconciler CronJob can enumerate S3 versions.
	// ClearSignatureErasurePending nulls both together with the pending flag
	// once S3 erasure is confirmed.
	require.NotNil(t, signatureKey, "signature_key must be preserved for the reconciler (LLD §8.7 K2)")
	require.NotNil(t, signatureImageHash, "signature_image_hash must be preserved for the reconciler (LLD §8.7 K2)")
	assert.Equal(t, "sig/toscrub", *signatureKey)
	assert.Equal(t, "abcd1234", *signatureImageHash)
	assert.Equal(t, "{}", credentials, "credentials jsonb must be empty object")

	// Non-PII defaults.
	assert.Equal(t, "UTC", timezone)
	assert.Equal(t, "en-US", locale)

	// signature_erasure_pending must be TRUE — user had a signature_key.
	assert.True(t, sigErasurePending,
		"LLD §8.7 K2: signature_erasure_pending must be set when the deleted user had a signature")

	// Child rows must be hard-deleted (LLD line 518).
	for _, table := range []string{"user_availability", "user_llm_preferences",
		"user_notification_preferences", "user_emails"} {
		var count int
		q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE user_id = $1 AND tenant_id = $2", table)
		require.NoError(t, rawPool.QueryRow(ctx, q, userID, tenantID).Scan(&count))
		assert.Zero(t, count, "LLD §8.7: %s rows must be hard-deleted on soft-delete", table)
	}

	// FindByID DOES return the scrubbed row per LLD §5.4.
	u, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err, "LLD §5.4: soft-deleted user must be returned via FindByID")
	assert.Equal(t, domain.UserStatusDeleted, u.Status)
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

// TestUserRepository_Update_NoOpReplay_DoesNotBumpRecordVersion verifies LLD §4.5:
// the touch_row trigger's WHEN (OLD.* IS DISTINCT FROM NEW.*) guard prevents an
// idempotent replay (identical field values) from bumping record_version or
// updated_at. Without this, a redelivered outbox event would invalidate any
// concurrent optimistic-lock holder's expected_version.
func TestUserRepository_Update_NoOpReplay_DoesNotBumpRecordVersion(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "noop@example.com")
	repo := pgadapter.NewUserRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	before, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	require.EqualValues(t, 1, before.RecordVersion)

	// Update with the SAME values — trigger's WHEN clause must skip the row.
	err = repo.Update(appCtx, before, nil)
	require.NoError(t, err)

	after, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, after.RecordVersion,
		"LLD §4.5: no-op UPDATE (identical values) must NOT bump record_version — "+
			"replayed at-least-once events must be idempotent so a concurrent optimistic-lock holder is never spuriously invalidated")
	assert.Equal(t, before.UpdatedAt, after.UpdatedAt,
		"LLD §4.5: no-op UPDATE must NOT bump updated_at")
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

// TestUserRepository_Update_ConcurrentVersionConflict verifies that when two
// goroutines race to update the same user record using the same record_version,
// exactly one succeeds and the other receives ErrVersionConflict (409). This
// exercises the compare-and-swap semantics in Update's WHERE record_version = $N
// clause at the real Postgres level — unit tests cannot cover this because they
// use mock repositories.
func TestUserRepository_Update_ConcurrentVersionConflict(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "concurrent@example.com")

	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Read initial state — both goroutines will use this same record_version.
	initial, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	version := initial.RecordVersion

	type result struct{ err error }
	ch := make(chan result, 2)

	// Both goroutines submit an update with the same record_version.
	// The DB's UPDATE WHERE record_version=N ensures only one can win.
	for _, name := range []string{"Goroutine-A", "Goroutine-B"} {
		go func(displayName string) {
			u := *initial
			u.DisplayName = displayName
			err := repo.Update(appCtx, &u, &version)
			ch <- result{err: err}
		}(name)
	}

	r1, r2 := <-ch, <-ch
	errs := []error{r1.err, r2.err}

	successes := 0
	conflicts := 0
	for _, e := range errs {
		if e == nil {
			successes++
		} else if errors.Is(e, domain.ErrVersionConflict) {
			conflicts++
		} else {
			t.Fatalf("unexpected error (not nil and not ErrVersionConflict): %v", e)
		}
	}
	assert.Equal(t, 1, successes, "exactly one goroutine must win the CAS race")
	assert.Equal(t, 1, conflicts, "exactly one goroutine must receive ErrVersionConflict")

	// The winning update bumped record_version; verify the DB reflects it.
	updated, err := repo.FindByID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Greater(t, updated.RecordVersion, version, "record_version must have been incremented by the winning update")
}

func seedUser(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, tenantID, userID uuid.UUID, email string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, email, now,
	)
	require.NoError(t, err)
}

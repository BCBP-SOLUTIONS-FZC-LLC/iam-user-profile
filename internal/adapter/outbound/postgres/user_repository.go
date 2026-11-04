package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
)

// UserRepository is the postgres-backed implementation of port.UserRepository.
//
// It carries two pools:
//   - pool     — the RLS-scoped app pool, used for every tenant-scoped operation.
//   - sysPool  — an optional BYPASSRLS pool used only by the compliance /
//     reconciler paths (LLD §4.4). When unset the same reads execute on the
//     app pool and RLS filters them out; production wiring must supply a
//     sysPool via WithSysPool so cross-tenant enumeration works. A
//     *pgcommon.Pool (not a raw *pgxpool.Pool) so it gets the same
//     slow-query tracing, Logger wiring, and Health() that the app pool
//     gets — it deliberately carries no GUCProvider, since a BYPASSRLS role
//     must see across every tenant regardless of any request-scoped GUC.
type UserRepository struct {
	pool    *pgcommon.Pool
	sysPool *pgcommon.Pool
}

func NewUserRepository(pool *pgcommon.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

// WithSysPool attaches a BYPASSRLS pool used by the erasure reconciler and the
// compliance-metric exporters. Passing nil clears it.
func (r *UserRepository) WithSysPool(sysPool *pgcommon.Pool) *UserRepository {
	r.sysPool = sysPool
	return r
}

func (r *UserRepository) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	var u domain.User
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		// LLD §5.4: soft-deleted rows ARE returned with their scrubbed fields
		// (status='deleted', email='deleted+<id>@invalid', display_name='Deleted user',
		// phone/job_title/credentials null). Dashboards and audit views reference
		// historical assignees; omitting deleted rows would break those surfaces.
		row := tx.QueryRow(ctx, `
			SELECT id, tenant_id, email, username, display_name, display_name_overridden,
			       job_title, job_title_overridden, timezone, locale, phone,
			       signature_key, signature_image_hash, signature_version_id, status, source, provisional, credentials,
			       signature_erasure_pending, last_idp_sync_at,
			       record_version, created_at, updated_at, deleted_at
			FROM users
			WHERE id = $1 AND tenant_id = $2`, userID, tenantID)
		return scanUser(row, &u)
	})
	if err != nil {
		if isNoRows(err) {
			return nil, domain.NewError(domain.ErrUserNotFound, fmt.Sprintf("user %s not found", userID))
		}
		return nil, err
	}
	return &u, nil
}

func (r *UserRepository) FindManyByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	if len(ids) == 0 {
		return []*domain.User{}, nil
	}
	// Build a Postgres array literal (e.g. "{uuid1,uuid2}") and cast with ::uuid[].
	// Passing []uuid.UUID directly fails in PgBouncer mode (simple query protocol)
	// because pgx cannot infer the array OID without a prepared statement.
	strs := make([]string, len(ids))
	for i, id := range ids {
		strs[i] = id.String()
	}
	pgArrayLiteral := "{" + strings.Join(strs, ",") + "}"

	var users []*domain.User
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		// LLD §5.4: soft-deleted rows ARE included in batch reads with scrubbed
		// fields (status='deleted'). Callers rely on this to distinguish "was
		// deleted" (present in `users` with status:deleted) from "never existed"
		// (present in `missing`). See §8.8.2 sequence and §16 test matrix.
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, email, username, display_name, display_name_overridden,
			       job_title, job_title_overridden, timezone, locale, phone,
			       signature_key, signature_image_hash, signature_version_id, status, source, provisional, credentials,
			       signature_erasure_pending, last_idp_sync_at,
			       record_version, created_at, updated_at, deleted_at
			FROM users
			WHERE id = ANY($1::uuid[]) AND tenant_id = $2`, pgArrayLiteral, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u domain.User
			if err := scanUser(rows, &u); err != nil {
				return err
			}
			users = append(users, &u)
		}
		return rows.Err()
	})
	return users, err
}

func (r *UserRepository) Upsert(ctx context.Context, user *domain.User) error {
	if user.Credentials == nil {
		user.Credentials = map[string]string{}
	}
	if user.Source == "" {
		user.Source = domain.UserSourceLocal
	}
	// json.Marshal(map[string]string{}) never returns error — string maps are always serialisable.
	credRaw, _ := json.Marshal(user.Credentials)
	credJSON := string(credRaw)
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO users (
				id, tenant_id, email, username, display_name, display_name_overridden,
				job_title, job_title_overridden, timezone, locale, phone,
				signature_key, signature_image_hash, status, source, provisional, credentials,
				created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,$18,$19)
			ON CONFLICT (id, tenant_id) DO UPDATE SET
				email                  = EXCLUDED.email,
				username               = EXCLUDED.username,
				display_name           = CASE WHEN users.display_name_overridden THEN users.display_name ELSE EXCLUDED.display_name END,
				job_title              = CASE WHEN users.job_title_overridden THEN users.job_title ELSE EXCLUDED.job_title END,
				timezone               = EXCLUDED.timezone,
				locale                 = EXCLUDED.locale,
				credentials            = EXCLUDED.credentials,
				-- LLD §5.4 #15: enrichment always clears provisional (a full
				-- IdP payload has arrived). One-way flip: once cleared, a later
				-- provisional=true replay must not re-set it.
				provisional            = false,
				-- LLD §5.4 #15: source is a one-way promotion — local rows
				-- become federated when the IdP first sees them, never the
				-- reverse. Preserve local unless upstream explicitly promotes.
				source                 = CASE
				                              WHEN users.source = 'local' AND EXCLUDED.source = 'federated' THEN 'federated'
				                              ELSE users.source
				                         END
				-- status is deliberately not updated: enrichment carries
				-- identity, and a status change here would bypass
				-- UserStatusChanged (and undo a disable that committed after
				-- the caller's read).
			-- LLD-mandated idempotency guard (§4.3, provisioning path):
			--   • deleted_at IS NULL — do not resurrect soft-deleted users.
			--   • Provisional row OR any incoming field differs — otherwise the
			--     UPDATE is a true no-op so touch_row's WHEN clause keeps
			--     updated_at / record_version stable across replayed events.
			--   • Overridden fields skipped in the diff so a replayed IdP event
			--     against a locally-overridden display_name/job_title does not
			--     mark the row hot.
			WHERE users.deleted_at IS NULL
			  AND (
			      users.provisional
			   OR users.email                                                            IS DISTINCT FROM EXCLUDED.email
			   OR users.username                                                         IS DISTINCT FROM EXCLUDED.username
			   OR (NOT users.display_name_overridden AND users.display_name              IS DISTINCT FROM EXCLUDED.display_name)
			   OR (NOT users.job_title_overridden    AND users.job_title                 IS DISTINCT FROM EXCLUDED.job_title)
			   OR users.timezone                                                         IS DISTINCT FROM EXCLUDED.timezone
			   OR users.locale                                                           IS DISTINCT FROM EXCLUDED.locale
			   OR users.credentials                                                      IS DISTINCT FROM EXCLUDED.credentials
			   OR (users.source = 'local' AND EXCLUDED.source = 'federated')
			)`,
			user.ID, user.TenantID, user.Email, user.Username,
			user.DisplayName, user.DisplayNameOverridden,
			user.JobTitle, user.JobTitleOverridden,
			user.Timezone, user.Locale, user.Phone,
			user.SignatureKey, user.SignatureImageHash,
			user.Status, user.Source, user.Provisional, credJSON,
			user.CreatedAt, user.UpdatedAt,
		)
		if err != nil {
			// unique_violation on the active-email index → surface as a domain conflict
			// so handleError returns 409 instead of leaking a raw DB message as 500.
			// pgcommon.IsUniqueViolation + pgcommon.ConstraintName replace the direct
			// *pgconn.PgError inspection so this package never imports pgconn directly.
			if pgcommon.IsUniqueViolation(err) {
				if strings.Contains(pgcommon.ConstraintName(err), "email") {
					return domain.NewError(domain.ErrUserAlreadyExists, "a user with this email already exists in this tenant")
				}
				if strings.Contains(pgcommon.ConstraintName(err), "username") {
					return domain.NewError(domain.ErrUserAlreadyExists, "a user with this username already exists in this tenant")
				}
			}
			return err
		}
		return nil
	})
}

func (r *UserRepository) Insert(ctx context.Context, user *domain.User) (bool, error) {
	if user.Credentials == nil {
		user.Credentials = map[string]string{}
	}
	if user.Source == "" {
		user.Source = domain.UserSourceLocal
	}
	credRaw, _ := json.Marshal(user.Credentials)
	var inserted bool
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO users (
				id, tenant_id, email, username, display_name, display_name_overridden,
				job_title, job_title_overridden, timezone, locale, phone,
				signature_key, signature_image_hash, status, source, provisional, credentials,
				created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,$18,$19)
			ON CONFLICT (id, tenant_id) DO NOTHING`,
			user.ID, user.TenantID, user.Email, user.Username,
			user.DisplayName, user.DisplayNameOverridden,
			user.JobTitle, user.JobTitleOverridden,
			user.Timezone, user.Locale, user.Phone,
			user.SignatureKey, user.SignatureImageHash,
			user.Status, user.Source, user.Provisional, string(credRaw),
			user.CreatedAt, user.UpdatedAt,
		)
		if err != nil {
			if pgcommon.IsUniqueViolation(err) {
				return domain.NewError(domain.ErrUserAlreadyExists, "a user with this email or username already exists in this tenant")
			}
			return err
		}
		inserted = tag.RowsAffected() == 1
		return nil
	})
	return inserted, err
}

func (r *UserRepository) LockLive(ctx context.Context, tenantID, userID uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	q := `SELECT status FROM users WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL FOR SHARE`
	if forUpdate {
		q = `SELECT status FROM users WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL FOR NO KEY UPDATE`
	}
	var status domain.UserStatus
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		return tx.QueryRow(ctx, q, userID, tenantID).Scan(&status)
	})
	if err != nil {
		if isNoRows(err) {
			return "", domain.NewError(domain.ErrUserNotFound, fmt.Sprintf("user %s not found", userID))
		}
		return "", err
	}
	return status, nil
}

func (r *UserRepository) Update(ctx context.Context, user *domain.User, expectedVersion *int64) error {
	if user.Status == domain.UserStatusDeleted {
		return fmt.Errorf("use SoftDelete to mark users as deleted")
	}
	if user.Credentials == nil {
		user.Credentials = map[string]string{}
	}
	// json.Marshal(map[string]string{}) never returns error — string maps are always serialisable.
	credRaw, _ := json.Marshal(user.Credentials)
	credJSON := string(credRaw)
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		// NULLIF on the nullable text columns (phone, signature_key, signature_image_hash)
		// preserves NULL for absent values. Without it, a domain object read from a NULL
		// column round-trips to '' on write, and OLD (NULL) IS DISTINCT FROM NEW ('') fires
		// the touch_row trigger — spuriously bumping record_version on idempotent replays
		// (LLD §4.5).
		// last_idp_sync_at uses COALESCE so a nil user.LastIdpSyncAt leaves the
		// column untouched: nil means "caller isn't advancing the IdP-sync
		// high-water mark," non-nil means "advance to this timestamp."
		// PatchIdentity uses this to fold TouchLastIdpSync into Update and
		// halve the record_version bump count for identity-plus-event_time
		// PATCHes (LLD §4.5 touch_row is per-UPDATE).
		// signature_erasure_pending is written every time so ClearSignature can
		// flip it to true (LLD §8.7 K2 — the reconciler CronJob then performs
		// version-aware S3 erasure across primary + replica buckets).
		const baseSQL = `UPDATE users SET
			email                     = $1,
			username                  = $2,
			display_name              = $3,
			display_name_overridden   = $4,
			job_title                 = $5,
			job_title_overridden      = $6,
			timezone                  = $7,
			locale                    = $8,
			phone                     = NULLIF($9, ''),
			credentials               = $10::jsonb,
			signature_key             = NULLIF($11, ''),
			signature_image_hash      = NULLIF($12, ''),
			status                    = $13,
			last_idp_sync_at          = COALESCE($14::timestamptz, last_idp_sync_at),
			signature_erasure_pending = $15,
			signature_version_id      = NULLIF($16, '')`

		var usernameArg *string
		if user.Username != "" {
			usernameArg = &user.Username
		}
		args := []any{
			user.Email, usernameArg,
			user.DisplayName, user.DisplayNameOverridden,
			user.JobTitle, user.JobTitleOverridden,
			user.Timezone, user.Locale, user.Phone,
			credJSON, user.SignatureKey, user.SignatureImageHash,
			user.Status, user.LastIdpSyncAt, user.SignatureErasurePending,
			user.SignatureVersionID,
		}

		// deleted_at IS NULL: same resurrection guard as Upsert's ON CONFLICT
		// clause above — a soft-deleted row must never be written back to a
		// non-deleted state via Update. The service layer (PatchIdentity)
		// already checks user.Status before calling Update; this is
		// defense-in-depth against any other/future caller that skips that
		// check, and against the FindByID-then-Update TOCTOU window where a
		// concurrent SoftDelete lands in between.
		//
		// Compare-and-swap, always: this statement writes EVERY column from a
		// snapshot the caller read before its transaction, so an unconditional
		// write would silently revert any change committed in between (a
		// concurrent IdP disable flipped back to active, a signature-erasure
		// request undone). The guard is the caller's expectedVersion when it
		// pinned one (client If-Match semantics → 409), else the version of
		// the snapshot itself (user.RecordVersion) — the service layer
		// re-reads and re-applies on that conflict (retryOnVersionConflict).
		// A zero RecordVersion means the struct was not read from the
		// database (record_version starts at 1), so there is nothing to
		// compare against.
		q := baseSQL + ` WHERE id = $17 AND tenant_id = $18 AND deleted_at IS NULL`
		args = append(args, user.ID, user.TenantID)
		guard := expectedVersion
		if guard == nil && user.RecordVersion > 0 {
			v := user.RecordVersion
			guard = &v
		}
		if guard != nil {
			q += ` AND record_version = $19`
			args = append(args, *guard)
		}

		result, err := tx.Exec(ctx, q, args...)
		if err != nil {
			// Email or username taken by another active user in the tenant:
			// a client-correctable conflict (409), not a 500 the IdP event
			// consumer would retry forever.
			if pgcommon.IsUniqueViolation(err) {
				return domain.NewError(domain.ErrUserAlreadyExists, "email or username already used by another user in this tenant")
			}
			return err
		}
		if result.RowsAffected() == 0 {
			if guard != nil {
				// Either the version moved on (a concurrent commit → 409, or a
				// re-read-and-retry in the service) or the row is gone /
				// soft-deleted (→ 404). Tell them apart in the same tx.
				var live bool
				if err := tx.QueryRow(ctx,
					`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL)`,
					user.ID, user.TenantID).Scan(&live); err != nil {
					return err
				}
				if live {
					return domain.NewError(domain.ErrVersionConflict, "record_version mismatch")
				}
				return domain.NewError(domain.ErrUserNotFound, "user not found or already deleted")
			}
			// Row disappeared between FindByID and Update (concurrent soft-delete).
			return domain.NewError(domain.ErrUserNotFound, "user not found or already deleted")
		}
		return nil
	})
}

func (r *UserRepository) UpsertPrimaryEmail(ctx context.Context, tenantID, userID uuid.UUID, email string) error {
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		// Soft-delete the current primary address — retained as history.
		if _, err := tx.Exec(ctx, `
			UPDATE user_emails
			SET deleted_at = now()
			WHERE user_id = $1 AND tenant_id = $2 AND is_primary = true AND deleted_at IS NULL`,
			userID, tenantID,
		); err != nil {
			return err
		}
		// Insert the new verified primary address. verified_at = now() because
		// Keycloak completes VERIFY_EMAIL before calling this endpoint.
		// The sync_primary_email trigger mirrors email → users.email (no-op
		// when email is unchanged, so record_version is not spuriously bumped).
		_, err := tx.Exec(ctx, `
			INSERT INTO user_emails (user_id, tenant_id, email, is_primary, verified_at)
			VALUES ($1, $2, $3, true, now())`,
			userID, tenantID, email,
		)
		if pgcommon.IsUniqueViolation(err) {
			return domain.NewError(domain.ErrUserAlreadyExists, "a user with this email already exists in this tenant")
		}
		return err
	})
}

func (r *UserRepository) SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error {
	now := time.Now().UTC()
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		// Scrub ALL PII fields (GDPR Art. 17 — right to erasure).
		// job_title, timezone, locale, and the *_overridden flags are included
		// because job title can identify an individual and the flags reveal that
		// the user actively customised their profile.
		// signature_erasure_pending: set true iff the row currently has a
		// signature_key. The reconciler CronJob (§8.7 K2) is responsible for
		// version-aware deletion in primary + CRR replica, then clears the flag.
		tag, err := tx.Exec(ctx, `
			UPDATE users SET
				status                    = 'deleted',
				deleted_at                = $1,
				email                     = 'deleted+' || id::text || '@invalid',
				username                  = NULL,
				display_name              = 'Deleted user',
				display_name_overridden   = false,
				-- LLD §8.7: job_title is scrubbed to NULL, not empty string —
				-- an empty string would show up in dashboards' "job title" column
				-- and blur the deleted-vs-empty distinction. NULL is unambiguous.
				job_title                 = NULL,
				job_title_overridden      = false,
				timezone                  = 'UTC',
				locale                    = 'en-US',
				credentials               = '{}',
				-- LLD §8.7 K2: preserve signature_key + signature_image_hash while
				-- signature_erasure_pending=true so the reconciler knows which S3
				-- object to version-erase. ClearSignatureErasurePending clears
				-- both fields on confirmed erasure.
				signature_erasure_pending = signature_key IS NOT NULL,
				phone                     = NULL
			WHERE id = $2 AND tenant_id = $3 AND deleted_at IS NULL`,
			now, userID, tenantID,
		)
		if err != nil {
			return err
		}
		// deleted_at IS NULL makes the scrub idempotent at the SQL level: a
		// concurrent delete (HTTP DELETE racing a TenantOffboarded scrub, or
		// a redelivered scrub on another replica) finds no row, so it must
		// not emit a second UserDeleted or overwrite deleted_at.
		if tag.RowsAffected() == 0 {
			return domain.NewError(domain.ErrUserNotFound, "user not found or already deleted")
		}
		// tenant_id is required: user_id is no longer globally unique after
		// migration 008 (composite PK). Scoping deletes to (user_id, tenant_id)
		// ensures only the correct tenant's child rows are removed.
		for _, q := range []string{
			`DELETE FROM user_availability WHERE user_id = $1 AND tenant_id = $2`,
			`DELETE FROM user_llm_preferences WHERE user_id = $1 AND tenant_id = $2`,
			`DELETE FROM user_notification_preferences WHERE user_id = $1 AND tenant_id = $2`,
			`DELETE FROM user_emails WHERE user_id = $1 AND tenant_id = $2`,
		} {
			if _, err := tx.Exec(ctx, q, userID, tenantID); err != nil {
				return err
			}
		}
		return nil
	})
}

// TouchLastIdpSync updates users.last_idp_sync_at inside the caller's tx.
// Trigger `touch_row` will bump updated_at + record_version as a side effect;
// that's fine — the recency guard runs before any other writes so this is the
// only write in the tx when nothing else changed.
func (r *UserRepository) TouchLastIdpSync(ctx context.Context, tenantID, userID uuid.UUID, at time.Time) error {
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE users SET last_idp_sync_at = GREATEST(COALESCE(last_idp_sync_at, $1), $1)
			WHERE id = $2 AND tenant_id = $3 AND deleted_at IS NULL`,
			at, userID, tenantID,
		)
		return err
	})
}

// ListActiveUserIDs returns the IDs of every non-deleted user in tenantID.
// Used by ProvisioningService.ScrubTenant (GAP-02) to enumerate the users a
// TenantOffboarded event must cascade-delete. Runs on the app pool (RLS):
// the consumer injects a synthetic GUC bound to the target tenant before
// calling this, since there is no per-request identity for an event
// delivery — see internal/adapter/inbound/consumer.
func (r *UserRepository) ListActiveUserIDs(ctx context.Context, tenantID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		var innerErr error
		ids, innerErr = queryAndDrain(
			func() (scanRows, error) {
				return tx.Query(ctx, `
					SELECT id FROM users
					WHERE tenant_id = $1 AND deleted_at IS NULL`, tenantID)
			},
			scanUUIDRows,
		)
		return innerErr
	})
	return ids, err
}

// ListSignatureErasurePending returns rows waiting for S3 version-aware
// deletion, in random order: rows whose erasure keeps failing stay pending,
// and with a deterministic order 100 of them would fill every batch and
// starve the rest. Called by the erasure reconciler CronJob; runs on sysPool
// (BYPASSRLS) so cross-tenant enumeration succeeds. When sysPool is unset the
// call falls back to the app pool — RLS will then filter out every row and
// this function returns an empty slice; the reconciler treats that as
// "nothing to do", so a mis-wired deployment is silent but harmless.
func (r *UserRepository) ListSignatureErasurePending(ctx context.Context, limit int) ([]port.PendingErasure, error) {
	if limit <= 0 {
		limit = 100
	}
	if r.sysPool != nil {
		var out []port.PendingErasure
		err := withPool(ctx, r.sysPool, func(tx pgcommon.Tx) error {
			var innerErr error
			out, innerErr = queryAndDrain(
				func() (scanRows, error) {
					return tx.Query(ctx, `
						SELECT tenant_id, id, COALESCE(signature_key, '')
						FROM users
						WHERE signature_erasure_pending = true
						ORDER BY random()
						LIMIT $1`, limit)
				},
				scanPendingErasureRows,
			)
			return innerErr
		})
		return out, err
	}
	var out []port.PendingErasure
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		var innerErr error
		out, innerErr = queryAndDrain(
			func() (scanRows, error) {
				return tx.Query(ctx, `
					SELECT tenant_id, id, COALESCE(signature_key, '')
					FROM users
					WHERE signature_erasure_pending = true
					ORDER BY random()
					LIMIT $1`, limit)
			},
			scanPendingErasureRows,
		)
		return innerErr
	})
	return out, err
}

func (r *UserRepository) ClearSignatureErasurePending(ctx context.Context, tenantID, userID uuid.UUID, erasedKey string) error {
	// LLD §8.7 K2: on confirmed S3 erasure, clear signature_key +
	// signature_image_hash + signature_version_id AND the pending flag
	// together. ClearSignature and SoftDelete deliberately leave these
	// populated so the reconciler knows which object (and version) to
	// version-erase — this call closes the loop.
	//
	// Conditional on what was actually erased: still pending, and still the
	// key the reconciler listed. A row that changed after the list (pending
	// cleared, or a different key) is left alone instead of having a live
	// signature reference nulled.
	//
	// The reconciler runs cross-tenant; the app-pool UPDATE would be filtered
	// out by RLS (no tenant GUC set). Prefer sysPool when available.
	pool := r.pool
	if r.sysPool != nil {
		pool = r.sysPool
	}
	return withPool(ctx, pool, func(tx pgcommon.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE users SET
				signature_erasure_pending = false,
				signature_key             = NULL,
				signature_image_hash      = NULL,
				signature_version_id      = NULL
			WHERE id = $1 AND tenant_id = $2
			  AND signature_erasure_pending
			  AND signature_key IS NOT DISTINCT FROM NULLIF($3, '')`,
			userID, tenantID, erasedKey,
		)
		return err
	})
}

// CountSignatureErasurePendingStale returns users whose erasure has been
// pending longer than olderThan, measured from signature_erasure_requested_at
// (stamped by the users_track_signature_erasure trigger when the flag flips
// true, migration 000001). updated_at was used before; any later profile
// write bumped it and hid a stuck erasure from the stale alert.
func (r *UserRepository) CountSignatureErasurePendingStale(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	if r.sysPool != nil {
		var n int64
		err := withPool(ctx, r.sysPool, func(tx pgcommon.Tx) error {
			return tx.QueryRow(ctx, `
				SELECT COUNT(*)::bigint
				FROM users
				WHERE signature_erasure_pending = true AND signature_erasure_requested_at < $1`,
				cutoff,
			).Scan(&n)
		})
		return n, err
	}
	var n int64
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*)::bigint
			FROM users
			WHERE signature_erasure_pending = true AND signature_erasure_requested_at < $1`,
			cutoff,
		).Scan(&n)
	})
	return n, err
}

func (r *UserRepository) CountSignatureErasurePending(ctx context.Context) (int64, error) {
	// Cross-tenant scalar count — prefer sysPool so RLS does not zero it.
	if r.sysPool != nil {
		var n int64
		err := withPool(ctx, r.sysPool, func(tx pgcommon.Tx) error {
			return tx.QueryRow(ctx, `
				SELECT COUNT(*)::bigint FROM users WHERE signature_erasure_pending = true`).Scan(&n)
		})
		return n, err
	}
	var n int64
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*)::bigint FROM users WHERE signature_erasure_pending = true`).Scan(&n)
	})
	return n, err
}

// compile-time interface assertion
var _ port.UserRepository = (*UserRepository)(nil)
var _ port.TenantUserLister = (*UserRepository)(nil)

func scanUser(row interface {
	Scan(...any) error
}, u *domain.User) error {
	// Nullable columns use *string so pgx can map SQL NULL → nil without error.
	// job_title is nullable per migration 000031 (LLD §8.7 GDPR scrub sets NULL);
	// non-scrubbed rows still hold '' by DEFAULT so live paths are unchanged.
	var email, username, phone, signatureKey, signatureImageHash, signatureVersionID, jobTitle *string
	var credJSON []byte
	err := row.Scan(
		&u.ID, &u.TenantID, &email, &username,
		&u.DisplayName, &u.DisplayNameOverridden,
		&jobTitle, &u.JobTitleOverridden,
		&u.Timezone, &u.Locale, &phone,
		&signatureKey, &signatureImageHash, &signatureVersionID,
		&u.Status, &u.Source, &u.Provisional, &credJSON,
		&u.SignatureErasurePending, &u.LastIdpSyncAt,
		&u.RecordVersion, &u.CreatedAt, &u.UpdatedAt, &u.DeletedAt,
	)
	if err != nil {
		return err
	}
	u.Email = email
	if username != nil {
		u.Username = *username
	}
	if jobTitle != nil {
		u.JobTitle = *jobTitle
	}
	if phone != nil {
		u.Phone = *phone
	}
	if signatureKey != nil {
		u.SignatureKey = *signatureKey
	}
	if signatureImageHash != nil {
		u.SignatureImageHash = *signatureImageHash
	}
	if signatureVersionID != nil {
		u.SignatureVersionID = *signatureVersionID
	}
	if len(credJSON) > 0 {
		creds := map[string]string{}
		if err := json.Unmarshal(credJSON, &creds); err != nil {
			return fmt.Errorf("decoding credentials: %w", err)
		}
		u.Credentials = creds
	}
	return nil
}

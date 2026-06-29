package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type UserRepository struct {
	pool *pgcommon.Pool
}

func NewUserRepository(pool *pgcommon.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

func (r *UserRepository) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	var u domain.User
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT id, tenant_id, email, username, display_name, display_name_overridden,
			       job_title, job_title_overridden, timezone, locale, phone,
			       signature_key, signature_image_hash, status, source, provisional, credentials,
			       record_version, created_at, updated_at, deleted_at
			FROM users
			WHERE id = $1 AND tenant_id = $2 AND status != 'deleted'`, userID, tenantID)
		return scanUser(row, &u)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrUserNotFound, fmt.Sprintf("user %s not found", userID))
		}
		return nil, err
	}
	return &u, nil
}

func (r *UserRepository) FindByIDIncludeDeleted(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	var u domain.User
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT id, tenant_id, email, username, display_name, display_name_overridden,
			       job_title, job_title_overridden, timezone, locale, phone,
			       signature_key, signature_image_hash, status, source, provisional, credentials,
			       record_version, created_at, updated_at, deleted_at
			FROM users
			WHERE id = $1 AND tenant_id = $2`, userID, tenantID)
		return scanUser(row, &u)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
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
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, email, username, display_name, display_name_overridden,
			       job_title, job_title_overridden, timezone, locale, phone,
			       signature_key, signature_image_hash, status, source, provisional, credentials,
			       record_version, created_at, updated_at, deleted_at
			FROM users
			WHERE id = ANY($1::uuid[]) AND tenant_id = $2 AND status != 'deleted'`, pgArrayLiteral, tenantID)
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
	credRaw, err := json.Marshal(user.Credentials)
	if err != nil {
		return fmt.Errorf("encoding credentials: %w", err)
	}
	credJSON := string(credRaw)
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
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
				provisional            = EXCLUDED.provisional AND users.provisional,
				status                 = EXCLUDED.status
			WHERE users.deleted_at IS NULL`,
			user.ID, user.TenantID, user.Email, user.Username,
			user.DisplayName, user.DisplayNameOverridden,
			user.JobTitle, user.JobTitleOverridden,
			user.Timezone, user.Locale, user.Phone,
			user.SignatureKey, user.SignatureImageHash,
			user.Status, user.Source, user.Provisional, credJSON,
			user.CreatedAt, user.UpdatedAt,
		)
		if err != nil {
			var pgErr *pgconn.PgError
<<<<<<< HEAD
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.NewError(domain.ErrUserAlreadyExists, "user already exists")
=======
			// unique_violation on the active-email index → surface as a domain conflict
			// so handleError returns 409 instead of leaking a raw DB message as 500.
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "email") {
				return domain.NewError(domain.ErrUserAlreadyExists, "a user with this email already exists in this tenant")
>>>>>>> origin/feat/schema-registry-ci-hardening
			}
			return err
		}
		return nil
	})
}

func (r *UserRepository) Update(ctx context.Context, user *domain.User, expectedVersion *int64) error {
	if user.Status == domain.UserStatusDeleted {
		return fmt.Errorf("use SoftDelete to mark users as deleted")
	}
	if user.Credentials == nil {
		user.Credentials = map[string]string{}
	}
	credRaw, err := json.Marshal(user.Credentials)
	if err != nil {
		return fmt.Errorf("encoding credentials: %w", err)
	}
	credJSON := string(credRaw)
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
		const baseSQL = `UPDATE users SET
			email                  = $1,
			username               = $2,
			display_name           = $3,
			display_name_overridden= $4,
			job_title              = $5,
			job_title_overridden   = $6,
			timezone               = $7,
			locale                 = $8,
			phone                  = $9,
			credentials            = $10::jsonb,
			signature_key          = $11,
			signature_image_hash   = $12,
			status                 = $13`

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
			user.Status,
		}

		var q string
		if expectedVersion != nil {
			q = baseSQL + ` WHERE id = $14 AND tenant_id = $15 AND record_version = $16`
			args = append(args, user.ID, user.TenantID, *expectedVersion)
		} else {
			q = baseSQL + ` WHERE id = $14 AND tenant_id = $15`
			args = append(args, user.ID, user.TenantID)
		}

		result, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			if expectedVersion != nil {
				return domain.NewError(domain.ErrVersionConflict, "record_version mismatch")
			}
			// Row disappeared between FindByID and Update (concurrent soft-delete).
			return domain.NewError(domain.ErrUserNotFound, "user not found or already deleted")
		}
		return nil
	})
}

func (r *UserRepository) UpsertPrimaryEmail(ctx context.Context, tenantID, userID uuid.UUID, email string) error {
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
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
		return err
	})
}

func (r *UserRepository) SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error {
	now := time.Now().UTC()
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
		// Scrub ALL PII fields (GDPR Art. 17 — right to erasure).
		// job_title, timezone, locale, and the *_overridden flags are included
		// because job title can identify an individual and the flags reveal that
		// the user actively customised their profile.
		_, err := tx.Exec(ctx, `
			UPDATE users SET
				status                  = 'deleted',
				deleted_at              = $1,
				email                   = 'deleted+' || id::text || '@invalid',
				username                = NULL,
				display_name            = 'Deleted user',
				display_name_overridden = false,
				job_title               = '',
				job_title_overridden    = false,
				timezone                = 'UTC',
				locale                  = 'en-US',
				credentials             = '{}',
				signature_key           = NULL,
				signature_image_hash    = NULL,
				phone                   = NULL
			WHERE id = $2 AND tenant_id = $3`,
			now, userID, tenantID,
		)
		if err != nil {
			return err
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

func scanUser(row interface {
	Scan(...any) error
}, u *domain.User) error {
	// Nullable columns use *string so pgx can map SQL NULL → nil without error.
	var username, phone, signatureKey, signatureImageHash *string
	var credJSON []byte
	err := row.Scan(
		&u.ID, &u.TenantID, &u.Email, &username,
		&u.DisplayName, &u.DisplayNameOverridden,
		&u.JobTitle, &u.JobTitleOverridden,
		&u.Timezone, &u.Locale, &phone,
		&signatureKey, &signatureImageHash,
		&u.Status, &u.Source, &u.Provisional, &credJSON,
		&u.RecordVersion, &u.CreatedAt, &u.UpdatedAt, &u.DeletedAt,
	)
	if err != nil {
		return err
	}
	if username != nil {
		u.Username = *username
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
	if len(credJSON) > 0 {
		creds := map[string]string{}
		if err := json.Unmarshal(credJSON, &creds); err != nil {
			return fmt.Errorf("decoding credentials: %w", err)
		}
		u.Credentials = creds
	}
	return nil
}

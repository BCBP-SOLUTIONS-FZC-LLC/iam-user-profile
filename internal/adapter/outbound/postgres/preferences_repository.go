package postgres

import (
	"context"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
)

type PreferencesRepository struct {
	pool *pgcommon.Pool
}

func NewPreferencesRepository(pool *pgcommon.Pool) *PreferencesRepository {
	return &PreferencesRepository{pool: pool}
}

func (r *PreferencesRepository) FindLLMPrefs(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMPreferences, error) {
	var p domain.LLMPreferences
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT user_id, tenant_id, preferred_model, writing_tone,
			       templates, context_documents, record_version, updated_at
			FROM user_llm_preferences
			WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID)
		var writingTone *string
		if err := row.Scan(
			&p.UserID, &p.TenantID, &p.PreferredModel, &writingTone,
			&p.Templates, &p.ContextDocuments, &p.RecordVersion, &p.UpdatedAt,
		); err != nil {
			return err
		}
		if writingTone != nil {
			p.WritingTone = *writingTone
		}
		return nil
	})
	if err != nil {
		if isNoRows(err) {
			return &domain.LLMPreferences{
				UserID:    userID,
				TenantID:  tenantID,
				UpdatedAt: time.Now().UTC(),
			}, nil
		}
		return nil, err
	}
	return &p, nil
}

func (r *PreferencesRepository) UpsertLLMPrefs(ctx context.Context, p *domain.LLMPreferences, expectedVersion *int64) error {
	// Ensure slices are non-nil so pgx sends {} rather than NULL for NOT NULL columns.
	if p.Templates == nil {
		p.Templates = []string{}
	}
	if p.ContextDocuments == nil {
		p.ContextDocuments = []string{}
	}
	// writing_tone is nullable: NULL means "not set". Pass a *string so pgx
	// sends NULL when the caller passes an empty string (no preference).
	var writingTone *string
	if p.WritingTone != "" {
		writingTone = &p.WritingTone
	}
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		if expectedVersion != nil {
			result, err := tx.Exec(ctx, `
				INSERT INTO user_llm_preferences (user_id, tenant_id, preferred_model, writing_tone, templates, context_documents)
				VALUES ($1,$2,$3,$4,$5,$6)
				ON CONFLICT (user_id, tenant_id) DO UPDATE SET
					preferred_model   = EXCLUDED.preferred_model,
					writing_tone      = EXCLUDED.writing_tone,
					templates         = EXCLUDED.templates,
					context_documents = EXCLUDED.context_documents
				WHERE user_llm_preferences.record_version = $7`,
				p.UserID, p.TenantID, p.PreferredModel, writingTone, p.Templates, p.ContextDocuments,
				*expectedVersion,
			)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				return domain.NewError(domain.ErrVersionConflict, "llm_preferences record_version mismatch")
			}
			return nil
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO user_llm_preferences (user_id, tenant_id, preferred_model, writing_tone, templates, context_documents)
			VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (user_id, tenant_id) DO UPDATE SET
				preferred_model   = EXCLUDED.preferred_model,
				writing_tone      = EXCLUDED.writing_tone,
				templates         = EXCLUDED.templates,
				context_documents = EXCLUDED.context_documents`,
			p.UserID, p.TenantID, p.PreferredModel, writingTone, p.Templates, p.ContextDocuments,
		)
		return err
	})
}

func (r *PreferencesRepository) FindNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID) ([]*domain.NotificationPreference, error) {
	var prefs []*domain.NotificationPreference
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT user_id, tenant_id, event_type, channels, urgency_threshold,
			       record_version, deleted_at, created_at, updated_at
			FROM user_notification_preferences
			WHERE user_id = $1 AND tenant_id = $2 AND deleted_at IS NULL
			ORDER BY event_type`, userID, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.NotificationPreference
			var channelStrs []string
			if err := rows.Scan(
				&p.UserID, &p.TenantID, &p.EventType, &channelStrs,
				&p.UrgencyThreshold, &p.RecordVersion, &p.DeletedAt, &p.CreatedAt, &p.UpdatedAt,
			); err != nil {
				return err
			}
			p.Channels = make([]domain.NotificationChannel, len(channelStrs))
			for i, s := range channelStrs {
				p.Channels[i] = domain.NotificationChannel(s)
			}
			prefs = append(prefs, &p)
		}
		return rows.Err()
	})
	return prefs, err
}

func (r *PreferencesRepository) ReplaceNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID, prefs []*domain.NotificationPreference) error {
	return withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		if _, err := tx.Exec(ctx,
			`DELETE FROM user_notification_preferences WHERE user_id = $1 AND tenant_id = $2`,
			userID, tenantID,
		); err != nil {
			return err
		}
		for _, p := range prefs {
			channelStrs := make([]string, len(p.Channels))
			for i, c := range p.Channels {
				channelStrs[i] = string(c)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO user_notification_preferences
				       (user_id, tenant_id, event_type, channels, urgency_threshold)
				VALUES ($1,$2,$3,$4,$5)`,
				userID, tenantID, p.EventType, channelStrs, p.UrgencyThreshold,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// FindNotifPrefsForUsers implements port.NotificationPrefsBatchReader (C-UP-2).
// Runs on the app pool inside the request transaction, so the tenant GUC (RLS)
// applies in addition to the explicit tenant_id predicate.
func (r *PreferencesRepository) FindNotifPrefsForUsers(ctx context.Context, tenantID uuid.UUID, userIDs []uuid.UUID) (map[uuid.UUID][]*domain.NotificationPreference, error) {
	out := make(map[uuid.UUID][]*domain.NotificationPreference)
	if len(userIDs) == 0 {
		return out, nil
	}
	// Array literal + cast: []uuid.UUID cannot be bound in PgBouncer
	// (simple-protocol) mode — same approach as UserRepository.FindManyByIDs.
	strs := make([]string, len(userIDs))
	for i, id := range userIDs {
		strs[i] = id.String()
	}
	pgArrayLiteral := "{" + strings.Join(strs, ",") + "}"
	err := withPool(ctx, r.pool, func(tx pgcommon.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT user_id, tenant_id, event_type, channels, urgency_threshold,
			       record_version, deleted_at, created_at, updated_at
			FROM user_notification_preferences
			WHERE user_id = ANY($1::uuid[]) AND tenant_id = $2 AND deleted_at IS NULL
			ORDER BY user_id, event_type`, pgArrayLiteral, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.NotificationPreference
			var channelStrs []string
			if err := rows.Scan(
				&p.UserID, &p.TenantID, &p.EventType, &channelStrs,
				&p.UrgencyThreshold, &p.RecordVersion, &p.DeletedAt, &p.CreatedAt, &p.UpdatedAt,
			); err != nil {
				return err
			}
			p.Channels = make([]domain.NotificationChannel, len(channelStrs))
			for i, s := range channelStrs {
				p.Channels[i] = domain.NotificationChannel(s)
			}
			out[p.UserID] = append(out[p.UserID], &p)
		}
		return rows.Err()
	})
	return out, err
}

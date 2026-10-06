package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type PreferencesService struct {
	prefs         port.PreferencesRepository
	cache         port.Cache
	db            port.TxRunner
	allowedModels func() []string
	log           port.Logger         // optional — see WithLogger
	users         port.UserRepository // see WithUserLock
}

func NewPreferencesService(
	prefs port.PreferencesRepository,
	cache port.Cache,
	db port.TxRunner,
	allowedModels func() []string,
) *PreferencesService {
	return &PreferencesService{prefs: prefs, cache: cache, db: db, allowedModels: allowedModels}
}

// WithUserLock makes every preference write lock the user's row first
// (UserRepository.LockLive) and read-modify-write inside that transaction.
// Without it two concurrent PATCHes of different LLM fields overwrite each
// other (the upsert has no compare-and-swap unless expected_version is
// sent), and a write racing a GDPR soft-delete re-creates the preference
// rows the delete just erased. Production always wires it (cmd/server).
func (s *PreferencesService) WithUserLock(users port.UserRepository) *PreferencesService {
	s.users = users
	return s
}

// lockUser is a no-op when WithUserLock was not called (unit tests).
func (s *PreferencesService) lockUser(txCtx context.Context, tenantID, userID uuid.UUID) error {
	if s.users == nil {
		return nil
	}
	_, err := s.users.LockLive(txCtx, tenantID, userID, true)
	return err
}

// WithLogger attaches log so cache-degraded-path warnings route through the
// same Zap-backed sink as the rest of the service (see logCtx). Optional —
// nil is a no-op (never slog.Default()); production always injects
// platform-gincommon's logger.NewLogger.
func (s *PreferencesService) WithLogger(log port.Logger) *PreferencesService {
	s.log = log
	return s
}

func (s *PreferencesService) GetLLMPrefs(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMPreferences, error) {
	cacheKey := s.cache.LLMPrefsKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, cacheKey); err == nil && raw != nil {
		var p domain.LLMPreferences
		if err := json.Unmarshal(raw, &p); err == nil {
			return &p, nil
		}
		logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "get_llm_prefs", "key", cacheKey)
		if err := s.cache.Delete(ctx, cacheKey); err != nil {
			logCtx(ctx, s.log).Warn("cache eviction failed", "op", "get_llm_prefs", "error", err.Error())
		}
	}

	prefs, err := s.prefs.FindLLMPrefs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	if raw, err := json.Marshal(prefs); err == nil {
		if err := s.cache.Fill(ctx, cacheKey, raw, cacheTTL(CacheBaseTTL)); err != nil {
			logCtx(ctx, s.log).Warn("cache set failed", "op", "get_llm_prefs", "error", err.Error())
		}
	}
	return prefs, nil
}

type UpdateLLMPrefsInput struct {
	PreferredModel   *string
	WritingTone      *string
	Templates        []string
	ContextDocuments []string
	ExpectedVersion  *int64
}

func (s *PreferencesService) UpdateLLMPrefs(ctx context.Context, tenantID, userID uuid.UUID, input UpdateLLMPrefsInput) (*domain.LLMPreferences, error) {
	if input.PreferredModel != nil {
		if err := s.validateModel(*input.PreferredModel); err != nil {
			return nil, err
		}
	}

	changed := false
	err := s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.lockUser(txCtx, tenantID, userID); err != nil {
			return err
		}
		// Read under the lock: merging this PATCH into a snapshot taken
		// before it would drop a concurrent PATCH's fields.
		existing, err := s.prefs.FindLLMPrefs(txCtx, tenantID, userID)
		if err != nil {
			return err
		}
		var changedFields []string
		if input.PreferredModel != nil {
			existing.PreferredModel = *input.PreferredModel
			changedFields = append(changedFields, domain.FieldPreferredModel)
		}
		if input.WritingTone != nil {
			existing.WritingTone = *input.WritingTone
			changedFields = append(changedFields, domain.FieldWritingTone)
		}
		if input.Templates != nil {
			existing.Templates = input.Templates
			changedFields = append(changedFields, domain.FieldTemplates)
		}
		if input.ContextDocuments != nil {
			existing.ContextDocuments = input.ContextDocuments
			changedFields = append(changedFields, domain.FieldContextDocuments)
		}
		// Nothing to change (e.g. a body of {} or only expected_version): no
		// write and no event. A UserUpdated with no changed_fields violates
		// its schema (minItems 1) and used to fail the request with 500. A
		// pinned expected_version that is already stale still fails.
		if len(changedFields) == 0 {
			if input.ExpectedVersion != nil && *input.ExpectedVersion != existing.RecordVersion {
				return domain.NewError(domain.ErrVersionConflict, "record_version mismatch")
			}
			return nil
		}
		changed = true
		existing.UpdatedAt = time.Now().UTC()
		if err := s.prefs.UpsertLLMPrefs(txCtx, existing, input.ExpectedVersion); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, changedFields))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !changed {
		return s.prefs.FindLLMPrefs(ctx, tenantID, userID)
	}

	// Invalidate both the raw prefs cache and the aggregated LLM context cache.
	if err := s.cache.Invalidate(ctx,
		s.cache.LLMPrefsKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
	); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "update_llm_prefs", "error", err.Error())
	}
	return s.prefs.FindLLMPrefs(ctx, tenantID, userID)
}

func (s *PreferencesService) GetNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID) ([]*domain.NotificationPreference, error) {
	cacheKey := s.cache.NotifPrefsKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, cacheKey); err == nil && raw != nil {
		var prefs []*domain.NotificationPreference
		if err := json.Unmarshal(raw, &prefs); err == nil {
			return prefs, nil
		}
		logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "get_notif_prefs", "key", cacheKey)
		if err := s.cache.Delete(ctx, cacheKey); err != nil {
			logCtx(ctx, s.log).Warn("cache eviction failed", "op", "get_notif_prefs", "error", err.Error())
		}
	}

	prefs, err := s.prefs.FindNotifPrefs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	if raw, err := json.Marshal(prefs); err == nil {
		if err := s.cache.Fill(ctx, cacheKey, raw, cacheTTL(CacheBaseTTL)); err != nil {
			logCtx(ctx, s.log).Warn("cache set failed", "op", "get_notif_prefs", "error", err.Error())
		}
	}
	return prefs, nil
}

func (s *PreferencesService) ReplaceNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID, prefs []*domain.NotificationPreference) ([]*domain.NotificationPreference, error) {
	for _, p := range prefs {
		// LLD §4.2 / §5.4(9): an empty channels[] is explicitly permitted and
		// means "muted for this event type" — do NOT reject it. Only enforce
		// the upper bound and per-channel validity.
		if len(p.Channels) > 4 {
			return nil, domain.NewError(domain.ErrInvalidChannel, "at most 4 channels are allowed")
		}
		for _, ch := range p.Channels {
			if _, ok := domain.ValidChannels[ch]; !ok {
				return nil, domain.NewError(domain.ErrInvalidChannel, "unknown channel: "+string(ch))
			}
		}
		if _, ok := domain.ValidUrgencies[p.UrgencyThreshold]; !ok {
			return nil, domain.NewError(domain.ErrInvalidUrgency, "unknown urgency: "+string(p.UrgencyThreshold))
		}
		p.UserID = userID
		p.TenantID = tenantID
	}

	err := s.db.RunInTx(ctx, func(txCtx context.Context) error {
		// Also orders this user's events: ReplaceNotifPrefs on an empty set
		// locks no row at all, and the outbox ordering key needs one.
		if err := s.lockUser(txCtx, tenantID, userID); err != nil {
			return err
		}
		if err := s.prefs.ReplaceNotifPrefs(txCtx, tenantID, userID, prefs); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, []string{domain.FieldNotificationPreferences}))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Invalidate(ctx, s.cache.NotifPrefsKey(tenantID, userID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "replace_notif_prefs", "error", err.Error())
	}
	return s.prefs.FindNotifPrefs(ctx, tenantID, userID)
}

func (s *PreferencesService) validateModel(model string) error {
	for _, m := range s.allowedModels() {
		if m == model {
			return nil
		}
	}
	return domain.NewError(domain.ErrUnknownModel, "model not in allow-list: "+model)
}

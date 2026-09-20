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
	log           port.Logger // optional — see WithLogger
}

func NewPreferencesService(
	prefs port.PreferencesRepository,
	cache port.Cache,
	db port.TxRunner,
	allowedModels func() []string,
) *PreferencesService {
	return &PreferencesService{prefs: prefs, cache: cache, db: db, allowedModels: allowedModels}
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
		if err := s.cache.Set(ctx, cacheKey, raw, cacheTTL(CacheBaseTTL)); err != nil {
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

	existing, err := s.prefs.FindLLMPrefs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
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
	existing.UpdatedAt = time.Now().UTC()

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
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

	// Invalidate both the raw prefs cache and the aggregated LLM context cache.
	if err := s.cache.Delete(ctx,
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
		if err := s.cache.Set(ctx, cacheKey, raw, cacheTTL(CacheBaseTTL)); err != nil {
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

	if err := s.cache.Delete(ctx, s.cache.NotifPrefsKey(tenantID, userID)); err != nil {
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

package service

import (
	"context"
	"encoding/json"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type LLMContextService struct {
	users port.UserRepository
	avail port.AvailabilityRepository
	prefs port.PreferencesRepository
	cache port.Cache
	log   port.Logger // optional — see WithLogger
}

func NewLLMContextService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
) *LLMContextService {
	return &LLMContextService{users: users, avail: avail, prefs: prefs, cache: cache}
}

// WithLogger attaches log so cache-degraded-path warnings route through the
// same Zap-backed sink as the rest of the service (see logCtx). Optional —
// nil is a no-op (never slog.Default()); production always injects
// platform-gincommon's logger.NewLogger.
func (s *LLMContextService) WithLogger(log port.Logger) *LLMContextService {
	s.log = log
	return s
}

func (s *LLMContextService) GetLLMContext(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMContext, error) {
	cacheKey := s.cache.LLMContextKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, cacheKey); err == nil && raw != nil {
		var lc domain.LLMContext
		if err := json.Unmarshal(raw, &lc); err == nil {
			return &lc, nil
		}
		logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "get_llm_context", "key", cacheKey)
		if err := s.cache.Delete(ctx, cacheKey); err != nil {
			logCtx(ctx, s.log).Warn("cache eviction failed", "op", "get_llm_context", "error", err.Error())
		}
	}

	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	llmPrefs, err := s.prefs.FindLLMPrefs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	templates := llmPrefs.Templates
	if templates == nil {
		templates = []string{}
	}
	contextDocs := llmPrefs.ContextDocuments
	if contextDocs == nil {
		contextDocs = []string{}
	}
	// Default to an empty map so JSON serialises as {} rather than null.
	// Downstream LLM services expect a map and may panic on a JSON null.
	creds := user.Credentials
	if creds == nil {
		creds = map[string]string{}
	}

	lc := &domain.LLMContext{
		UserID:             userID,
		TenantID:           tenantID,
		DisplayName:        user.DisplayName,
		JobTitle:           user.JobTitle,
		Timezone:           user.Timezone,
		Locale:             user.Locale,
		Credentials:        creds,
		PreferredModel:     llmPrefs.PreferredModel,
		WritingTone:        llmPrefs.WritingTone,
		Templates:          templates,
		ContextDocuments:   contextDocs,
		AvailabilityStatus: avail.Status,
		Deleted:            user.Status == domain.UserStatusDeleted,
	}

	if raw, err := json.Marshal(lc); err == nil {
		if err := s.cache.Fill(ctx, cacheKey, raw, cacheTTL(CacheBaseTTL)); err != nil {
			logCtx(ctx, s.log).Warn("cache set failed", "op", "get_llm_context", "error", err.Error())
		}
	}
	return lc, nil
}

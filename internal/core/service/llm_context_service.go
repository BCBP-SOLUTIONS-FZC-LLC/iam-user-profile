package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type LLMContextService struct {
	users port.UserRepository
	avail port.AvailabilityRepository
	prefs port.PreferencesRepository
	cache port.Cache
}

func NewLLMContextService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
) *LLMContextService {
	return &LLMContextService{users: users, avail: avail, prefs: prefs, cache: cache}
}

func (s *LLMContextService) GetLLMContext(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMContext, error) {
	cacheKey := s.cache.LLMContextKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, cacheKey); err == nil && raw != nil {
		var lc domain.LLMContext
		if err := json.Unmarshal(raw, &lc); err == nil {
			return &lc, nil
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

	lc := &domain.LLMContext{
		UserID:             userID,
		TenantID:           tenantID,
		DisplayName:        user.DisplayName,
		JobTitle:           user.JobTitle,
		Timezone:           user.Timezone,
		Locale:             user.Locale,
		PreferredModel:     llmPrefs.PreferredModel,
		WritingTone:        llmPrefs.WritingTone,
		Templates:          llmPrefs.Templates,
		ContextDocuments:   llmPrefs.ContextDocuments,
		AvailabilityStatus: avail.Status,
	}

	if raw, err := json.Marshal(lc); err == nil {
		_ = s.cache.Set(ctx, cacheKey, raw, cacheTTL(300*time.Second))
	}
	return lc, nil
}

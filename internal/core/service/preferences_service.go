package service

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type PreferencesService struct {
	prefs         port.PreferencesRepository
	cache         port.Cache
	db            TxRunner
	allowedModels func() []string
}

func NewPreferencesService(
	prefs port.PreferencesRepository,
	cache port.Cache,
	db TxRunner,
	allowedModels func() []string,
) *PreferencesService {
	return &PreferencesService{prefs: prefs, cache: cache, db: db, allowedModels: allowedModels}
}

func (s *PreferencesService) GetLLMPrefs(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMPreferences, error) {
	return s.prefs.FindLLMPrefs(ctx, tenantID, userID)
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

	if input.PreferredModel != nil {
		existing.PreferredModel = *input.PreferredModel
	}
	if input.WritingTone != nil {
		existing.WritingTone = *input.WritingTone
	}
	if input.Templates != nil {
		existing.Templates = input.Templates
	}
	if input.ContextDocuments != nil {
		existing.ContextDocuments = input.ContextDocuments
	}
	existing.UpdatedAt = time.Now().UTC()

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		return s.prefs.UpsertLLMPrefs(txCtx, existing, input.ExpectedVersion)
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.LLMContextKey(tenantID, userID))
	return s.prefs.FindLLMPrefs(ctx, tenantID, userID)
}

func (s *PreferencesService) GetNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID) ([]*domain.NotificationPreference, error) {
	return s.prefs.FindNotifPrefs(ctx, tenantID, userID)
}

func (s *PreferencesService) ReplaceNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID, prefs []*domain.NotificationPreference) ([]*domain.NotificationPreference, error) {
	for _, p := range prefs {
		if _, ok := domain.ValidChannels[p.Channel]; !ok {
			return nil, domain.NewError(domain.ErrInvalidChannel, "unknown channel: "+string(p.Channel))
		}
		if _, ok := domain.ValidUrgencies[p.UrgencyThreshold]; !ok {
			return nil, domain.NewError(domain.ErrInvalidUrgency, "unknown urgency: "+string(p.UrgencyThreshold))
		}
		p.UserID = userID
		p.TenantID = tenantID
	}

	err := s.db.RunInTx(ctx, func(txCtx context.Context) error {
		return s.prefs.ReplaceNotifPrefs(txCtx, tenantID, userID, prefs)
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.NotifPrefsKey(tenantID, userID))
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

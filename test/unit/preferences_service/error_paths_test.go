package preferences_service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── UpdateLLMPrefs: UpsertLLMPrefs error ─────────────────────────────────────

func TestUpdateLLMPrefs_UpsertError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	upsertErr := errors.New("upsert failed")
	prefsRepo := &errorOnUpsertPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: upsertErr}
	svc := service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })

	model := "claude-sonnet-4-6"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, upsertErr)
}

// ── ReplaceNotifPrefs: repo error ─────────────────────────────────────────────

func TestReplaceNotifPrefs_RepoError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	replaceErr := errors.New("replace failed")
	prefsRepo := &errorOnReplaceRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: replaceErr}
	svc := service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channel: domain.ChannelEmail, UrgencyThreshold: domain.UrgencyAny},
		})
	require.Error(t, err)
	assert.ErrorIs(t, err, replaceErr)
}

// ── GetLLMPrefs: FindLLMPrefs error ──────────────────────────────────────────

func TestGetLLMPrefs_FindError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	findErr := errors.New("find failed")
	prefsRepo := &errorOnFindLLMPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: findErr}
	svc := service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })

	_, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, findErr)
}

// ── UpdateLLMPrefs: FindLLMPrefs error ───────────────────────────────────────

func TestUpdateLLMPrefs_FindLLMPrefsError(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	findErr := errors.New("find prefs failed")
	prefsRepo := &errorOnFindLLMPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: findErr}
	svc := service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })

	model := "claude-sonnet-4-6"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, findErr)
}

// ── GetNotifPrefs: FindNotifPrefs error ───────────────────────────────────────

func TestGetNotifPrefs_FindError_Propagated(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	findErr := errors.New("notif find failed")
	prefsRepo := &errorOnFindNotifRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: findErr}
	svc := service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })

	_, err := svc.GetNotifPrefs(context.Background(), tenantID, userID)
	require.Error(t, err)
	assert.ErrorIs(t, err, findErr)
}

// ── helper fakes ──────────────────────────────────────────────────────────────

type errorOnUpsertPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errorOnUpsertPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return r.err
}

type errorOnReplaceRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errorOnReplaceRepo) ReplaceNotifPrefs(_ context.Context, _, _ uuid.UUID, _ []*domain.NotificationPreference) error {
	return r.err
}

type errorOnFindLLMPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errorOnFindLLMPrefsRepo) FindLLMPrefs(_ context.Context, _, _ uuid.UUID) (*domain.LLMPreferences, error) {
	return nil, r.err
}

type errorOnFindNotifRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errorOnFindNotifRepo) FindNotifPrefs(_ context.Context, _, _ uuid.UUID) ([]*domain.NotificationPreference, error) {
	return nil, r.err
}

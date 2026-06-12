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

var allowedModels = []string{"claude-sonnet-4-6", "claude-opus-4-7"}

func newSvc(prefsRepo *fixtures.FakePreferencesRepo) *service.PreferencesService {
	return service.NewPreferencesService(prefsRepo, fixtures.NewMockCache(), &fixtures.FakeTxRunner{},
		func() []string { return allowedModels })
}

// ── GetLLMPrefs ───────────────────────────────────────────────────────────────

func TestGetLLMPrefs_DefaultsWhenAbsent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, p.UserID)
	assert.Equal(t, "", p.PreferredModel)
}

func TestGetLLMPrefs_ReturnsStored(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "claude-opus-4-7",
	}
	svc := newSvc(prefsRepo)

	p, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-4-7", p.PreferredModel)
}

// ── UpdateLLMPrefs ────────────────────────────────────────────────────────────

func TestUpdateLLMPrefs_ValidModel(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	model := "claude-sonnet-4-6"
	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", p.PreferredModel)
}

func TestUpdateLLMPrefs_UnknownModel(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	model := "gpt-99-turbo"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUnknownModel))
}

func TestUpdateLLMPrefs_Templates(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		Templates: []string{"tmpl-a", "tmpl-b"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"tmpl-a", "tmpl-b"}, p.Templates)
}

func TestUpdateLLMPrefs_ContextDocuments(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		ContextDocuments: []string{"doc-1"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"doc-1"}, p.ContextDocuments)
}

func TestUpdateLLMPrefs_AllFields(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	model := "claude-opus-4-7"
	tone := "casual"
	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel:   &model,
		WritingTone:      &tone,
		Templates:        []string{"t1", "t2"},
		ContextDocuments: []string{"d1"},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-4-7", p.PreferredModel)
	assert.Equal(t, "casual", p.WritingTone)
	assert.Equal(t, []string{"t1", "t2"}, p.Templates)
}

func TestUpdateLLMPrefs_VersionConflict(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, RecordVersion: 10,
	}
	svc := newSvc(prefsRepo)

	wrongVersion := int64(3)
	model := "claude-sonnet-4-6"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel:  &model,
		ExpectedVersion: &wrongVersion,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrVersionConflict))
}

// ── GetNotifPrefs ─────────────────────────────────────────────────────────────

func TestGetNotifPrefs_EmptyByDefault(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs, err := svc.GetNotifPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, prefs)
}

// ── ReplaceNotifPrefs ─────────────────────────────────────────────────────────

func TestReplaceNotifPrefs_Valid(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channel: domain.ChannelEmail, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "approval.required", Channel: domain.ChannelInApp, UrgencyThreshold: domain.UrgencyHigh},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	assert.Len(t, result, 2)
}

func TestReplaceNotifPrefs_InvalidChannel(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channel: "telegram", UrgencyThreshold: domain.UrgencyAny},
		})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidChannel))
}

func TestReplaceNotifPrefs_InvalidUrgency(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channel: domain.ChannelEmail, UrgencyThreshold: "low"},
		})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidUrgency))
}

func TestReplaceNotifPrefs_AllChannels(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs := []*domain.NotificationPreference{
		{EventType: "a", Channel: domain.ChannelEmail, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "b", Channel: domain.ChannelSMS, UrgencyThreshold: domain.UrgencyNormal},
		{EventType: "c", Channel: domain.ChannelInApp, UrgencyThreshold: domain.UrgencyHigh},
		{EventType: "d", Channel: domain.ChannelPush, UrgencyThreshold: domain.UrgencyCritical},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	assert.Len(t, result, 4)
}

func TestReplaceNotifPrefs_ReplacesAll(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.NotifPrefs[userID] = []*domain.NotificationPreference{
		{EventType: "old.event", Channel: domain.ChannelEmail, UrgencyThreshold: domain.UrgencyAny},
	}
	svc := newSvc(prefsRepo)

	newPrefs := []*domain.NotificationPreference{
		{EventType: "new.event", Channel: domain.ChannelPush, UrgencyThreshold: domain.UrgencyCritical},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, newPrefs)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "new.event", result[0].EventType)
}

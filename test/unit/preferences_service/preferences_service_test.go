package preferences_service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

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
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, p.UserID)
	assert.Equal(t, "", p.PreferredModel)
}

func TestGetLLMPrefs_ReturnsStored(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		Templates: []string{"tmpl-a", "tmpl-b"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"tmpl-a", "tmpl-b"}, p.Templates)
}

func TestUpdateLLMPrefs_ContextDocuments(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		ContextDocuments: []string{"doc-1"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"doc-1"}, p.ContextDocuments)
}

func TestUpdateLLMPrefs_AllFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	model := "claude-opus-4-7"
	tone := "concise"
	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel:   &model,
		WritingTone:      &tone,
		Templates:        []string{"t1", "t2"},
		ContextDocuments: []string{"d1"},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-4-7", p.PreferredModel)
	assert.Equal(t, "concise", p.WritingTone)
	assert.Equal(t, []string{"t1", "t2"}, p.Templates)
}

func TestUpdateLLMPrefs_VersionConflict(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs, err := svc.GetNotifPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, prefs)
}

// ── ReplaceNotifPrefs ─────────────────────────────────────────────────────────

func TestReplaceNotifPrefs_Valid(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "approval.required", Channels: []domain.NotificationChannel{domain.ChannelInApp}, UrgencyThreshold: domain.UrgencyHigh},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	assert.Len(t, result, 2)
}

func TestReplaceNotifPrefs_InvalidChannel(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channels: []domain.NotificationChannel{"telegram"}, UrgencyThreshold: domain.UrgencyAny},
		})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidChannel))
}

func TestReplaceNotifPrefs_InvalidUrgency(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: "low"},
		})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidUrgency))
}

func TestReplaceNotifPrefs_AllChannels(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs := []*domain.NotificationPreference{
		{EventType: "a", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "b", Channels: []domain.NotificationChannel{domain.ChannelSMS}, UrgencyThreshold: domain.UrgencyNormal},
		{EventType: "c", Channels: []domain.NotificationChannel{domain.ChannelInApp}, UrgencyThreshold: domain.UrgencyHigh},
		{EventType: "d", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyCritical},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	assert.Len(t, result, 4)
}

func TestReplaceNotifPrefs_ReplacesAll(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.NotifPrefs[userID] = []*domain.NotificationPreference{
		{EventType: "old.event", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	svc := newSvc(prefsRepo)

	newPrefs := []*domain.NotificationPreference{
		{EventType: "new.event", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyCritical},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, newPrefs)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "new.event", result[0].EventType)
}

// LLD §4.2 / §5.4(9): an empty channels[] is an explicit mute, not an error.
// Confirms ReplaceNotifPrefs accepts and persists an empty channels array.
func TestReplaceNotifPrefs_EmptyChannels_AcceptedAsMuted(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "x", Channels: nil, UrgencyThreshold: domain.UrgencyAny},
		})
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Empty(t, result[0].Channels, "empty channels[] must persist as muted")
}

func TestReplaceNotifPrefs_TooManyChannels_Error(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID,
		[]*domain.NotificationPreference{
			{
				EventType:        "x",
				Channels:         []domain.NotificationChannel{domain.ChannelEmail, domain.ChannelSMS, domain.ChannelInApp, domain.ChannelPush, domain.ChannelEmail},
				UrgencyThreshold: domain.UrgencyAny,
			},
		})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidChannel))
}

func TestReplaceNotifPrefs_MultipleChannels_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())

	prefs := []*domain.NotificationPreference{
		{
			EventType:        "task.assigned",
			Channels:         []domain.NotificationChannel{domain.ChannelEmail, domain.ChannelInApp},
			UrgencyThreshold: domain.UrgencyHigh,
		},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, []domain.NotificationChannel{domain.ChannelEmail, domain.ChannelInApp}, result[0].Channels)
}

// ── GetLLMPrefs: cache hit ─────────────────────────────────────────────────────

func TestGetLLMPrefs_CacheHit(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	prefs := &domain.LLMPreferences{UserID: userID, TenantID: tenantID, PreferredModel: "cached-model"}
	raw, _ := json.Marshal(prefs)
	_ = cache.Set(context.Background(), cache.LLMPrefsKey(tenantID, userID), raw, time.Minute)

	// Failing repo proves the cache path is taken (DB would error if called).
	svc := service.NewPreferencesService(
		&errorOnFindLLMPrefsRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: errors.New("db")},
		cache, &fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	p, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "cached-model", p.PreferredModel)
}

// ── GetNotifPrefs: cache hit ───────────────────────────────────────────────────

func TestGetNotifPrefs_CacheHit(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	cache := fixtures.NewMockCache()
	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	raw, _ := json.Marshal(prefs)
	_ = cache.Set(context.Background(), cache.NotifPrefsKey(tenantID, userID), raw, time.Minute)

	// Failing repo proves the cache path is taken.
	svc := service.NewPreferencesService(
		&errorOnFindNotifRepo{FakePreferencesRepo: fixtures.NewFakePreferencesRepo(), err: errors.New("db")},
		cache, &fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	result, err := svc.GetNotifPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "task.assigned", result[0].EventType)
}

// ── GetLLMPrefs: cache.Set failure is non-fatal ───────────────────────────────

func TestGetLLMPrefs_CacheSetError_DoesNotFail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnSetMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	p, err := svc.GetLLMPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, p.UserID)
}

// ── GetNotifPrefs: cache.Set failure is non-fatal ─────────────────────────────

func TestGetNotifPrefs_CacheSetError_DoesNotFail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnSetMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	result, err := svc.GetNotifPrefs(context.Background(), tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, result)
}

// ── UpdateLLMPrefs: EventPublisher branch ─────────────────────────────────────

func TestUpdateLLMPrefs_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockContextEventPublisher()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return allowedModels },
	)

	model := "claude-sonnet-4-6"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	assert.Equal(t, userID, events[0].UserID)
}

// ── UpdateLLMPrefs: cache.Delete failure is non-fatal ─────────────────────────

func TestUpdateLLMPrefs_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	model := "claude-sonnet-4-6"
	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", p.PreferredModel)
}

// ── ReplaceNotifPrefs: EventPublisher branch ──────────────────────────────────

func TestReplaceNotifPrefs_PublishesEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockContextEventPublisher()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return allowedModels },
	)

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
}

// ── ReplaceNotifPrefs: cache.Delete failure is non-fatal ──────────────────────

func TestReplaceNotifPrefs_CacheDeleteError_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewFailingOnDeleteMockCache(errors.New("cache down")),
		&fixtures.FakeTxRunner{},
		func() []string { return allowedModels },
	)

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	require.Len(t, result, 1)
}

// ── UpdateLLMPrefs: all valid writing tones ───────────────────────────────────

// TC: each valid tone value is accepted at the service layer
func TestUpdateLLMPrefs_WritingTone_AllValid(t *testing.T) {
	t.Parallel()
	validTones := []string{"formal", "technical", "concise", "persuasive", "neutral"}
	for _, tone := range validTones {
		t.Run(tone, func(t *testing.T) {
			tenantID, userID := uuid.New(), uuid.New()
			svc := newSvc(fixtures.NewFakePreferencesRepo())

			toneCopy := tone
			p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
				WritingTone: &toneCopy,
			})
			require.NoError(t, err)
			assert.Equal(t, tone, p.WritingTone)
		})
	}
}

// TC: all valid urgency thresholds are accepted
func TestReplaceNotifPrefs_AllUrgencyThresholds(t *testing.T) {
	t.Parallel()
	urgencies := []domain.UrgencyThreshold{
		domain.UrgencyAny, domain.UrgencyNormal, domain.UrgencyHigh, domain.UrgencyCritical,
	}
	for _, urgency := range urgencies {
		t.Run(string(urgency), func(t *testing.T) {
			tenantID, userID := uuid.New(), uuid.New()
			svc := newSvc(fixtures.NewFakePreferencesRepo())
			prefs := []*domain.NotificationPreference{
				{EventType: "test.event", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: urgency},
			}
			result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
			require.NoError(t, err)
			require.Len(t, result, 1)
			assert.Equal(t, urgency, result[0].UrgencyThreshold)
		})
	}
}

// TC: replace with empty list deletes all preferences
func TestReplaceNotifPrefs_EmptyList_DeletesAll(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.NotifPrefs[userID] = []*domain.NotificationPreference{
		{EventType: "old.event", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	svc := newSvc(prefsRepo)

	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, []*domain.NotificationPreference{})
	require.NoError(t, err)
	assert.Empty(t, result, "replacing with empty list must delete all preferences")
}

// TC: event_type is open vocabulary (any string accepted)
func TestReplaceNotifPrefs_OpenVocabularyEventType(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())
	prefs := []*domain.NotificationPreference{
		{EventType: "custom.business.event.v3", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyHigh},
	}
	result, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "custom.business.event.v3", result[0].EventType)
}

// TC: idempotent replace (call twice with same data — second is a no-op)
func TestReplaceNotifPrefs_Idempotent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	svc := newSvc(fixtures.NewFakePreferencesRepo())
	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}

	result1, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	result2, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)
	assert.Equal(t, len(result1), len(result2))
}

// TC: correct version for LLM prefs update succeeds
func TestUpdateLLMPrefs_CorrectVersion_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, RecordVersion: 5,
	}
	svc := newSvc(prefsRepo)

	correctVersion := int64(5)
	model := "claude-sonnet-4-6"
	p, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel:  &model,
		ExpectedVersion: &correctVersion,
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", p.PreferredModel)
}
